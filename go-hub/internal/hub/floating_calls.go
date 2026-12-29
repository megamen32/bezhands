package hub

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/megamen32/gptadmin/go-hub/internal/hub/floating"
	"github.com/megamen32/gptadmin/go-shellmcp/remotemcp"
)

const floatingNotSent = string(remotemcp.NotSent)

// floatingOutcome is the end of one call, on this Hub or on another one.
type floatingOutcome struct {
	State   string         `json:"state"`
	Result  map[string]any `json:"result,omitempty"`
	Problem string         `json:"problem,omitempty"`
}

func (o floatingOutcome) known() bool { return o.State == string(remotemcp.Answered) }

func (o floatingOutcome) encoded() (raw []byte, left bool) {
	return orderedJSON(o), o.State != floatingNotSent
}

// runFloatingJob carries one queued relay job to a floating server.
func (s *Server) runFloatingJob(id string, r floating.Record, birth floating.Birth) {
	job, ok := s.takeFloatingJob(id)
	if !ok {
		return
	}
	ctx, stop := context.WithTimeout(s.floating.ctx, floating.CallLimit)
	defer stop()
	go s.stopWithFloatingJob(ctx, stop, id)
	run := floatingRun{ID: id, Name: r.Name, Revision: r.Revision(), Scope: floatingScope(job.Caller)}
	if job.Method == "tools/call" {
		run.Tool, run.Arguments = firstString(job.Params, "name"), mapValue(job.Params["arguments"])
		if !r.Allows(run.Tool) {
			s.finishFloatingJob(id, nil, map[string]any{"code": "tool_not_allowed", "message": "this tool is not among the allowed tools of " + r.Target(), "executed": false})
			return
		}
		// A call that changes nothing may run twice, so it needs no votes.
		if !s.floating.seen(r.Name).ReadOnly[run.Tool] && job.RequestKey != "" {
			run.Key, run.birth = sha256Hex([]byte(job.RequestKey)), birth
		}
	}
	outcome, failure := s.callFloating(ctx, r, run)
	if failure != nil {
		s.finishFloatingJob(id, nil, failure)
		return
	}
	s.finishFloatingJob(id, outcome.Result, nil)
}

// callFloating asks for the right to run the call, then lets one Hub send it.
func (s *Server) callFloating(ctx context.Context, r floating.Record, run floatingRun) (floatingOutcome, map[string]any) {
	others, away, err := s.floatingVoters(ctx)
	if err != nil {
		return floatingOutcome{}, floatingRefusal("not_leading", err.Error())
	}
	settle := func(bool) {}
	if run.Key != "" {
		var verdict floating.Verdict
		var earlier map[string]string
		verdict, earlier, settle = s.claimFloating(run, len(others)+1, present(others, away))
		switch verdict {
		case floating.Conflict:
			return floatingOutcome{}, floatingRefusal("idempotency_conflict", "idempotency_key was already used for different arguments")
		case floating.Refused:
			return floatingOutcome{}, floatingRefusal("no_majority", "too few Hubs confirmed that this call is new, so it was not sent; repeat it in a moment")
		case floating.Repeated:
			return s.earlierFloating(ctx, earlier)
		case floating.Forgotten:
			return floatingOutcome{}, map[string]any{"code": outcomeUnknownCode, "message": "most Hubs restarted after a crash and cannot tell whether a call with this key ran before it, so nothing was sent now. Check the effect; to run it again, call without idempotency_key"}
		}
	}
	outcome := s.sendFloatingFrom(ctx, run, append([]string{s.ordered.id}, present(others, away)...))
	settle(outcome.State != floatingNotSent)
	switch {
	case outcome.State == floatingNotSent:
		return outcome, floatingRefusal("server_unreachable", r.Target()+" could not be reached from any Hub: "+outcome.Problem)
	case !outcome.known():
		return outcome, map[string]any{"code": outcomeUnknownCode, "message": "the call left for " + r.Target() + ", but no answer came: " + outcome.Problem}
	case outcome.Problem != "":
		return outcome, map[string]any{"code": "mcp_server_error", "message": outcome.Problem}
	}
	return outcome, nil
}

func floatingRefusal(code, message string) map[string]any {
	return map[string]any{"code": code, "message": message, "executed": false, "retryable": true}
}

type keyBirthKey struct{}

// withKeyBirth notes the age of a key where the key is chosen. One that this
// Hub has just made was never used; a UUIDv7 of the client carries its time.
func withKeyBirth(r *http.Request, key string, made, repeated bool) *http.Request {
	birth := floating.Birth{New: made && !repeated, Mine: repeated}
	if issued, timed := operationNumberIssued(key); timed && !made {
		birth.Issued = issued
	}
	return r.WithContext(context.WithValue(r.Context(), keyBirthKey{}, birth))
}

// floatingKey keeps in a derived key the time that the client's number carries,
// so that it survives the way to another Hub. Other targets go by the key alone.
func (s *Server) floatingKey(r *http.Request, target, key string) string {
	request, _ := r.Context().Value(operationRequestKey{}).(*operationRequest)
	if _, floats := s.floatingRecord(target); !floats || request == nil || key == "" {
		return key
	}
	request.mu.Lock()
	number := request.number
	request.mu.Unlock()
	if _, timed := operationNumberIssued(number); !timed {
		return key
	}
	rest := sha256Hex([]byte(key))
	return number[:14] + "7" + rest[:3] + "-8" + rest[3:6] + "-" + rest[6:18]
}

func keyBirth(r *http.Request) (birth floating.Birth) {
	if r != nil {
		birth, _ = r.Context().Value(keyBirthKey{}).(floating.Birth)
	}
	return birth
}

func present(ids []string, away map[string]bool) []string {
	var here []string
	for _, id := range ids {
		if !away[id] {
			here = append(here, id)
		}
	}
	return here
}

// claimFloating gets the right to send one attempt. earlier names, by Hub, the
// runs that hold the key already. settle must follow a Run verdict.
//
// A key that this Hub has just made waits for nobody: no other call can have it.
// The other Hubs still learn it, in case the client uses it again elsewhere.
// Fewer than three Hubs have no majority, so there this Hub writes its claims
// down before any other call.
func (s *Server) claimFloating(run floatingRun, voters int, others []string) (floating.Verdict, map[string]string, func(left bool)) {
	f := s.floating
	claim := floating.Claim{Birth: run.birth, Key: run.Key, Token: rand.Text(), Fingerprint: sha256Hex(orderedJSON([]any{run.Name, run.Tool, run.Arguments}))}
	own, earlier := f.claims.Ask(claim, s.now()), map[string]string{}
	if id, known := f.runs.ByKey(run.Key); known {
		earlier[s.ordered.id] = id
	}
	replies, ended := s.shareClaim(claim, others)
	settle := func(left bool) {
		f.claims.Settle(claim.Key, claim.Token, left, s.now())
		if voters < 3 {
			go f.keepClaims(s.now())
		}
		ended(left)
	}
	if run.birth.New {
		if voters < 3 {
			go f.keepClaims(s.now())
		}
		return floating.Run, nil, settle
	}
	var answers []floating.Answer
	decide := func() floating.Verdict {
		if run.birth.Mine {
			return floating.DecideMine(own, answers, claim.Fingerprint)
		}
		return floating.Decide(voters, own, answers, claim.Fingerprint)
	}
	verdict := decide()
	for left := len(others); left > 0 && (verdict != floating.Run || voters < 3 && !run.birth.Mine); left-- {
		if reply := <-replies; reply.Answer != nil {
			answers = append(answers, *reply.Answer)
			if reply.RunID != "" {
				earlier[reply.Node] = reply.RunID
			}
		}
		verdict = decide()
	}
	if verdict == floating.Run && voters < 3 && !f.keepClaims(s.now()) {
		verdict = floating.Refused
	}
	if verdict != floating.Run {
		settle(false)
	}
	return verdict, earlier, settle
}

// shareClaim tells the other Hubs of a claim and, after ended, of its end. Each
// Hub gets the two in this order. A Hub that does not answer leaves an empty reply.
func (s *Server) shareClaim(claim floating.Claim, others []string) (replies chan floatingReply, ended func(left bool)) {
	replies = make(chan floatingReply, len(others))
	end := make(chan bool, len(others))
	for _, peer := range others {
		go func() {
			ask := func(what floatingAsk) floatingReply {
				ctx, stop := context.WithTimeout(s.floating.ctx, orderedWitnessTimeout)
				defer stop()
				reply, _ := s.askFloating(ctx, peer, what)
				return reply
			}
			replies <- ask(floatingAsk{Claim: &claim})
			select {
			case left := <-end:
				ask(floatingAsk{Settle: &floatingSettle{Key: claim.Key, Token: claim.Token, Left: left}})
			case <-s.floating.ctx.Done():
			}
		}()
	}
	return replies, func(left bool) {
		for range others {
			end <- left
		}
	}
}

// earlierFloating answers a repeated call with what became of the first one.
func (s *Server) earlierFloating(ctx context.Context, earlier map[string]string) (floatingOutcome, map[string]any) {
	for node, id := range earlier {
		outcome, lost := s.awaitFloating(ctx, node, id)
		if !lost && outcome.known() {
			if outcome.Problem != "" {
				return outcome, map[string]any{"code": "mcp_server_error", "message": outcome.Problem}
			}
			return outcome, nil
		}
	}
	return floatingOutcome{}, map[string]any{"code": outcomeUnknownCode, "message": "this call was already asked for, and the Hub that ran it no longer tells how it ended"}
}

func (s *Server) awaitFloating(ctx context.Context, node, id string) (floatingOutcome, bool) {
	if node != s.ordered.id {
		return s.followFloating(ctx, node, id)
	}
	var data []byte
	for {
		progress := s.floating.runs.Wait(ctx, id, len(data))
		if progress.State != floating.Done {
			return floatingOutcome{}, true
		}
		if data = append(data, progress.Data...); len(data) >= progress.Total {
			break
		}
	}
	return decodeFloatingOutcome(data)
}

// sendFloatingFrom tries one Hub after another, but only while the call has
// certainly not left.
func (s *Server) sendFloatingFrom(ctx context.Context, run floatingRun, nodes []string) floatingOutcome {
	last := floatingOutcome{State: floatingNotSent, Problem: "no Hub is available"}
	for _, node := range nodes {
		if ctx.Err() != nil {
			break
		}
		outcome := s.sendFloatingAt(ctx, run, node)
		s.floating.saw(run.Name, s.now(), node, outcome.Problem, readOnlyTools(run, outcome))
		if outcome.State != floatingNotSent {
			return outcome
		}
		log.Printf("floating MCP unreachable name=%s node=%s problem=%q", run.Name, node, outcome.Problem)
		if last.Problem == "no Hub is available" || node == s.ordered.id {
			last = outcome
		}
	}
	return last
}

func (s *Server) sendFloatingAt(ctx context.Context, run floatingRun, node string) floatingOutcome {
	if node == s.ordered.id {
		s.floating.runs.Start(s.floating.ctx, run.ID, run.Key, func(own context.Context) ([]byte, bool) {
			own, stop := context.WithCancel(own)
			defer stop()
			defer context.AfterFunc(ctx, stop)()
			return s.sendFloating(own, run).encoded()
		})
		outcome, lost := s.awaitFloating(s.floating.ctx, node, run.ID)
		if lost {
			return floatingOutcome{State: string(remotemcp.Unknown), Problem: "this Hub is stopping"}
		}
		return outcome
	}
	if len(orderedJSON(run)) > floatingRunBytes {
		return floatingOutcome{State: floatingNotSent, Problem: "the arguments are too large to hand over to another Hub"}
	}
	started, stop := context.WithTimeout(ctx, orderedWitnessTimeout)
	defer stop()
	// Without an answer the run may have started all the same: asking about it
	// tells, and bars a start that is still on its way.
	reply, err := s.askFloating(started, node, floatingAsk{Run: &run})
	if err == nil && !reply.Started {
		return floatingOutcome{State: floatingNotSent, Problem: "the other Hub refused the call"}
	}
	outcome, lost := s.followFloating(ctx, node, run.ID)
	if lost {
		return floatingOutcome{State: string(remotemcp.Unknown), Problem: "the Hub that sent the call stopped answering"}
	}
	return outcome
}

// sendFloating is the only place that contacts a floating server.
func (s *Server) sendFloating(ctx context.Context, run floatingRun) floatingOutcome {
	r, known := s.floatingRecord(floating.Target + run.Name)
	if !known || r.Revision() != run.Revision {
		return floatingOutcome{State: floatingNotSent, Problem: "this Hub does not have the current record yet"}
	}
	headers, err := r.Headers(s.cfg.OAuthClientSecret, s.cfg.PreviousSecret)
	if err != nil {
		return floatingOutcome{State: floatingNotSent, Problem: err.Error()}
	}
	server := remotemcp.Server{Name: r.Name, URL: r.URL, Headers: headers, Scope: run.Scope}
	if run.Tool == "" {
		tools, err := s.floating.pool.Tools(ctx, server)
		if err != nil {
			return floatingOutcome{State: floatingNotSent, Problem: floatingProblem(err)}
		}
		allowed := make([]any, 0, len(tools))
		for _, tool := range tools {
			if r.Allows(firstString(tool, "name")) {
				allowed = append(allowed, tool)
			}
		}
		return floatingOutcome{State: string(remotemcp.Answered), Result: map[string]any{"tools": allowed}}
	}
	call := s.floating.pool.Call(ctx, server, run.Tool, run.Arguments, nil)
	outcome := floatingOutcome{State: string(call.State), Result: call.Result}
	if call.Err != nil {
		outcome.Problem = floatingProblem(call.Err)
	}
	return outcome
}

func floatingProblem(err error) string {
	if remotemcp.AuthorizationRequired(err) {
		return "the server refused the stored credentials (HTTP 401); set new headers"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "no answer in time"
	}
	return err.Error()
}

func readOnlyTools(run floatingRun, outcome floatingOutcome) map[string]bool {
	if run.Tool != "" || !outcome.known() {
		return nil
	}
	marked := map[string]bool{}
	for _, raw := range sliceValue(outcome.Result["tools"]) {
		tool := mapValue(raw)
		if mapValue(tool["annotations"])["readOnlyHint"] == true {
			marked[firstString(tool, "name")] = true
		}
	}
	return marked
}

// floatingScope keeps the sessions of different callers apart.
func floatingScope(caller *taskCaller) string {
	if caller == nil {
		return ""
	}
	return connectionDigest("floating-v1", caller.ProfileID, caller.ClientID, caller.Subject, caller.ConnectionID, caller.TokenID)
}

func (s *Server) takeFloatingJob(id string) (relayJob, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	job := s.relayJobs[id]
	if job == nil || job.Status != "queued" {
		return relayJob{}, false
	}
	queue := s.relayQueues[job.AgentID]
	for i, queued := range queue {
		if queued == id {
			s.relayQueues[job.AgentID] = append(queue[:i:i], queue[i+1:]...)
			break
		}
	}
	job.Status, job.StartedAt = "running", nowFloat()
	if err := s.saveTaskStateLocked(id); err != nil {
		log.Printf("task dispatch commit failed: %v", err)
		job.Status, job.DoneAt, job.Error = "failed", nowFloat(), taskPersistenceFailure(err)["error"]
		s.cond.Broadcast()
		return relayJob{}, false
	}
	return *job, true
}

// stopWithFloatingJob ends the call when its job is cancelled.
func (s *Server) stopWithFloatingJob(ctx context.Context, stop context.CancelFunc, id string) {
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.mu.Lock()
			job := s.relayJobs[id]
			over := job != nil && taskTerminal(job.Status)
			s.mu.Unlock()
			if over {
				stop()
				return
			}
		}
	}
}

func (s *Server) finishFloatingJob(id string, result map[string]any, failure any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	job := s.relayJobs[id]
	if job == nil || taskTerminal(job.Status) {
		return
	}
	if err := s.finishRelayJobLocked(job, result, failure); err != nil {
		log.Printf("task result commit failed: %v", err)
	}
}

// notExecuted: the failure states that nothing ran, so the same key may be used
// again.
func notExecuted(failure any) bool { return mapValue(failure)["executed"] == false }

func decodeFloatingOutcome(data []byte) (outcome floatingOutcome, lost bool) {
	lost = json.Unmarshal(data, &outcome) != nil
	return outcome, lost
}

// floatingOwnerRequest gives the owner of a personal server the connection that
// a managed child gets from its machine. Nobody else passes the owner check.
func floatingOwnerRequest(r *http.Request, agent Agent) *http.Request {
	if r == nil || firstString(agent.Meta, "owner_profile_id") == "" || !agentOwnerProfileAllowed(r, agent) || !profileAllowsTarget(r, agent.AgentID) {
		return r
	}
	scope := connectionScope{Target: agent.AgentID, Key: connectionPrincipal(r), Instance: "network"}
	return r.WithContext(context.WithValue(r.Context(), connectionContextKey{}, scope))
}
