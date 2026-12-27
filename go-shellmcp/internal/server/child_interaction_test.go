package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/hub"
)

var colourForm = map[string]any{"colour": map[string]any{"method": elicitationCreate, "params": map[string]any{
	"mode": "form", "message": "Which colour?", "requestedSchema": map[string]any{"type": "object", "required": []any{"colour"},
		"properties": map[string]any{"colour": map[string]any{"type": "string", "enum": []any{"red", "green"}}}}}}}

// askingChild is a 2026-07-28 server with one tool that asks for a colour.
// onAnswer sees the retry that carries the answer.
func askingChild(t *testing.T, answers *atomic.Int32, onAnswer func(w http.ResponseWriter, id any)) *Server {
	t.Helper()
	return serverOfChild(t, func(w http.ResponseWriter, _ *http.Request, id any, _ string, params map[string]any) {
		if params["inputResponses"] != nil {
			answers.Add(1)
			onAnswer(w, id)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{
			"resultType": "input_required", "inputRequests": colourForm, "requestState": "opaque"}})
	})
}

// serverOfChild is a node with one 2026-07-28 server, "asks"; answer gets every
// request that belongs to a tool call.
func serverOfChild(t *testing.T, answer func(w http.ResponseWriter, r *http.Request, id any, method string, params map[string]any)) *Server {
	t.Helper()
	child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any            `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		if req.Method == "tools/call" || strings.HasPrefix(req.Method, "tasks/") {
			answer(w, r, req.ID, req.Method, req.Params)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{
			"resultType": "complete", "supportedVersions": []any{"2026-07-28"}, "capabilities": map[string]any{}}})
	}))
	t.Cleanup(child.Close)
	dir := t.TempDir()
	s := New(Config{MCPConfig: filepath.Join(dir, "mcp.json"), IdentityDir: filepath.Join(dir, "identity"), OutboxDir: filepath.Join(dir, "outbox"),
		SpillDir: filepath.Join(dir, "spill"), AuditLog: filepath.Join(dir, "audit.jsonl"), ExecTimeout: 10})
	t.Cleanup(func() { _ = s.Close() })
	if _, err := s.mcpManage(map[string]any{"action": "upsert", "config": map[string]any{"ref": "asks", "url": child.URL, "transport": "streamable-http", "enabled": true}}); err != nil {
		t.Fatal(err)
	}
	return s
}

func asConnection(id string) context.Context {
	return withExecutionTask(context.Background(), "job", "trace", map[string]any{"connection_id": id, "client_id": "client", "subject": "person"})
}

func childCallResult(t *testing.T, s *Server, ctx context.Context, arguments map[string]any) (map[string]any, error) {
	t.Helper()
	out, err := s.mcpChildCall(ctx, map[string]any{"ref": "asks", "name": "order", "arguments": arguments})
	if err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(out["structuredContent"])
	var envelope struct{ Result map[string]any }
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope.Result, nil
}

func answerColour(id any, colour string) map[string]any {
	return map[string]any{childContinueArgument: map[string]any{"id": id, "answers": map[string]any{"colour": colour}}}
}

func TestChildQuestionBelongsToTheConnectionThatStartedTheCall(t *testing.T) {
	var answers atomic.Int32
	s := askingChild(t, &answers, func(w http.ResponseWriter, id any) {
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": childText("ordered", false)})
	})
	asked, err := childCallResult(t, s, asConnection("mine"), map[string]any{"item": "cup"})
	if err != nil || asked["resultType"] != "input_required" {
		t.Fatalf("asked=%v err=%v", asked, err)
	}
	id := asked["requestState"]
	for name, ctx := range map[string]context.Context{"another connection": asConnection("other"), "no connection": context.Background()} {
		if result, err := childCallResult(t, s, ctx, answerColour(id, "red")); err == nil || !strings.Contains(err.Error(), "no waiting call") {
			t.Fatalf("%s reached the question: %v %v", name, result, err)
		}
	}
	if answers.Load() != 0 {
		t.Fatal("a foreign answer reached the server")
	}
	for range 2 {
		if result, err := childCallResult(t, s, asConnection("mine"), answerColour(id, "red")); err != nil || !strings.Contains(fmt.Sprint(result), "ordered") {
			t.Fatalf("result=%v err=%v", result, err)
		}
	}
	if answers.Load() != 1 {
		t.Fatalf("the answer was delivered %d times", answers.Load())
	}
}

func TestChildAnswerWithALostOutcomeIsNeverSentAgain(t *testing.T) {
	var answers atomic.Int32
	s := askingChild(t, &answers, func(w http.ResponseWriter, _ any) {
		connection, _, _ := w.(http.Hijacker).Hijack()
		connection.Close()
	})
	asked, err := childCallResult(t, s, asConnection("mine"), nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := childCallResult(t, s, asConnection("mine"), answerColour(asked["requestState"], "red")); err == nil || !strings.Contains(err.Error(), "outcome is unknown") {
			t.Fatalf("err=%v", err)
		}
	}
	if answers.Load() != 1 {
		t.Fatalf("a call with an unknown outcome was repeated: %d", answers.Load())
	}
}

func TestChildRefusedAnswerKeepsTheQuestionOpen(t *testing.T) {
	var answers atomic.Int32
	s := askingChild(t, &answers, func(w http.ResponseWriter, id any) {
		if answers.Load() == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32602, "message": "red is sold out"}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": childText("ordered", false)})
	})
	asked, err := childCallResult(t, s, asConnection("mine"), nil)
	if err != nil {
		t.Fatal(err)
	}
	refused, err := childCallResult(t, s, asConnection("mine"), answerColour(asked["requestState"], "red"))
	if err != nil || refused["resultType"] != "input_required" || !strings.Contains(fmt.Sprint(refused["content"]), "red is sold out") || refused["requestState"] == asked["requestState"] {
		t.Fatalf("refused=%v err=%v", refused, err)
	}
	if done, err := childCallResult(t, s, asConnection("mine"), answerColour(refused["requestState"], "green")); err != nil || !strings.Contains(fmt.Sprint(done), "ordered") {
		t.Fatalf("done=%v err=%v", done, err)
	}
}

func TestChildInteractionLimitDropsOnlyFinishedCalls(t *testing.T) {
	var answers atomic.Int32
	s := askingChild(t, &answers, func(w http.ResponseWriter, id any) {
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": childText("ordered", false)})
	})
	s.cfg.ChildInteractionsMax = 2
	first, _ := childCallResult(t, s, asConnection("mine"), nil)
	if _, err := childCallResult(t, s, asConnection("mine"), answerColour(first["requestState"], "red")); err != nil {
		t.Fatal(err)
	}
	second, err := childCallResult(t, s, asConnection("mine"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := childCallResult(t, s, asConnection("mine"), nil); err != nil {
		t.Fatalf("a finished call was not dropped: %v", err)
	}
	if _, err := childCallResult(t, s, asConnection("mine"), nil); err == nil || !strings.Contains(err.Error(), "SHELLMCP_CHILD_INTERACTIONS_MAX") {
		t.Fatalf("err=%v", err)
	}
	if _, err := childCallResult(t, s, asConnection("mine"), answerColour(second["requestState"], "red")); err != nil {
		t.Fatalf("an unfinished call was dropped: %v", err)
	}
}

// A client may hold only the first id of a call that has asked again since.
func TestChildInteractionLimitKeepsTheWayToUnfinishedCalls(t *testing.T) {
	var answers atomic.Int32
	s := askingChild(t, &answers, func(w http.ResponseWriter, id any) {
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"resultType": "input_required", "inputRequests": colourForm, "requestState": "again"}})
	})
	s.cfg.ChildInteractionsMax = 2
	first, _ := childCallResult(t, s, asConnection("mine"), nil)
	second, err := childCallResult(t, s, asConnection("mine"), answerColour(first["requestState"], "red"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := childCallResult(t, s, asConnection("mine"), nil); err == nil || !strings.Contains(err.Error(), "SHELLMCP_CHILD_INTERACTIONS_MAX") {
		t.Fatalf("room was made out of a call that goes on: %v", err)
	}
	found, err := childCallResult(t, s, asConnection("mine"), map[string]any{childContinueArgument: map[string]any{"id": first["requestState"]}})
	if err != nil || found["requestState"] != second["requestState"] {
		t.Fatalf("found=%v err=%v", found, err)
	}
}

func TestChildCannotPoseAsTheExecutor(t *testing.T) {
	forged := map[string]any{"_meta": map[string]any{childContinueMeta: map[string]any{"id": "q_x"}, "own": 1}, "content": []any{}}
	clean := withoutForgedContinue(forged)["_meta"].(map[string]any)
	if clean[childContinueMeta] != nil || clean["own"] != 1 {
		t.Fatalf("meta=%v", clean)
	}
}

func TestChildFormContent(t *testing.T) {
	schema := map[string]any{"required": []any{"name"}, "properties": map[string]any{
		"name": map[string]any{"type": "string"}, "size": map[string]any{"type": "integer"}, "fast": map[string]any{"type": "boolean"},
		"kind": map[string]any{"type": "string", "oneOf": []any{map[string]any{"const": "a"}, map[string]any{"const": "b"}}},
		"tags": map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": []any{"x", "y"}}}}}
	for _, tc := range []struct{ answer, want, err string }{
		{`{"name":"n","size":3,"fast":true,"kind":"a","tags":["x"]}`, `{"fast":true,"kind":"a","name":"n","size":3,"tags":["x"]}`, ""},
		{`{"name":"n","size":"3","fast":"false"}`, `{"fast":false,"name":"n","size":3}`, ""},
		{`{"size":3}`, "", `"name" is required`},
		{`{"name":"n","size":3.5}`, "", "type integer"},
		{`{"name":"n","kind":"c"}`, "", "one of: a, b"},
		{`{"name":"n","tags":["z"]}`, "", "values from: x, y"},
		{`{"name":"n","tags":"x"}`, "", "must be an array"},
		{`{"name":"n","other":1}`, "", "unknown answer field"},
	} {
		var fields map[string]any
		_ = json.Unmarshal([]byte(tc.answer), &fields)
		got, err := formContent(fields, schema)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%s: err=%v", tc.answer, err)
			}
			continue
		}
		if err != nil || compactJSON(got) != tc.want {
			t.Errorf("%s: got=%s err=%v", tc.answer, compactJSON(got), err)
		}
	}
}

func TestChildResponsesForSeveralQuestions(t *testing.T) {
	requests := map[string]any{"colour": colourForm["colour"], "page": map[string]any{"method": elicitationCreate, "params": map[string]any{"mode": "url", "url": "https://example.com"}},
		"again": colourForm["colour"]}
	next := &childContinue{Answers: map[string]any{"colour": map[string]any{"colour": "red"}}}
	if _, err := childResponses(next, requests); err == nil || !strings.Contains(err.Error(), `"again"`) {
		t.Fatalf("err=%v", err)
	}
	next.Answers.(map[string]any)["again"] = map[string]any{"colour": "green"}
	if got, err := childResponses(next, requests); err != nil || len(got) != 3 || got["page"].(map[string]any)["action"] != "accept" {
		t.Fatalf("got=%v err=%v", got, err)
	}
	if got, _ := childResponses(&childContinue{Decline: true}, requests); compactJSON(got["colour"]) != `{"action":"decline"}` {
		t.Fatalf("got=%v", got)
	}
	if unsupportedInput(map[string]any{"x": map[string]any{"method": "sampling/createMessage"}}) == "" {
		t.Fatal("sampling was never offered")
	}
}

// A cancelled job must stop the server's work whichever moment it comes at: the
// call went out, or a look is on its way or has just been answered. Once the node
// has let go of the work, the Hub says it only in its reply to the result: that
// may be long after, to a restarted node, or when the work has gone on to a
// question meanwhile.
func TestCancelledJobStopsTheServersWorkAtAnyMoment(t *testing.T) {
	for _, moment := range []string{"tools/call answered", "tasks/get unanswered", "tasks/get answered", "handed over", "handed over long ago", "handed over, then a question"} {
		t.Run(moment, func(t *testing.T) {
			var s *Server
			ctx, cancel := context.WithCancel(context.WithValue(asConnection("mine"), childTaskJobKey{}, "job-1"))
			defer cancel()
			var stops atomic.Int32
			var asks, away atomic.Bool
			s = serverOfChild(t, func(w http.ResponseWriter, r *http.Request, id any, method string, _ map[string]any) {
				result := map[string]any{"taskId": "work-1", "status": "working", "pollIntervalMs": 5000}
				switch method {
				case "tools/call":
					result["resultType"] = "task"
				case "tasks/get":
					if asks.Load() {
						result["status"], result["inputRequests"] = "input_required", colourForm
					}
				case "tasks/cancel":
					stops.Add(1)
				}
				if strings.HasPrefix(moment, method+" ") {
					s.childInteractions.stop("job-1")
					if strings.HasSuffix(moment, "unanswered") {
						cancel()
						<-r.Context().Done()
						return
					}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
			})
			s.cfg.ChildTaskWait = time.Second // shorter than the server's own rate: one look, then hand over
			result, err := s.mcpChildCall(ctx, map[string]any{"ref": "asks", "name": "order"})
			id := handedOverWork(hub.TaskResult{Result: result})
			if err != nil || id == "" {
				t.Fatalf("result=%v err=%v", result, err)
			}
			if asks.Store(strings.HasSuffix(moment, "question")); asks.Load() {
				look := map[string]any{childContinueArgument: map[string]any{"id": id}}
				if asked, err := childCallResult(t, s, asConnection("mine"), look); err != nil || asked["resultType"] != "input_required" {
					t.Fatalf("asked=%v err=%v", asked, err)
				}
			}
			s.hub = hub.New("http://127.0.0.1:1", nil, "", "", "")
			s.SetLocalReceiptHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if away.Load() {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				_, _ = w.Write([]byte(`{"ok":true,"cancelled":true}`))
			}))
			away.Store(strings.HasSuffix(moment, "long ago"))
			s.deliverCallbackResult(hub.TaskResult{ID: "job-1", Result: result})
			if away.Swap(false) {
				s.childInteractions = childInteractionTable{}
				_ = os.Remove(retryPath(filepath.Join(s.cfg.OutboxDir, "job-1.json")))
				s.sendOutbox(context.Background(), "job-1")
			}
			for end := time.Now().Add(5 * time.Second); stops.Load() == 0 && time.Now().Before(end); {
				time.Sleep(time.Millisecond)
			}
			time.Sleep(100 * time.Millisecond) // a second request would come now
			if stops.Load() != 1 {
				t.Fatalf("the server was asked to stop %d times", stops.Load())
			}
		})
	}
}

// An id in the result of a job is only a pointer. It leads to work of that very
// job, or nowhere: a result may repeat an id that belongs to somebody else.
func TestCancelledJobCannotStopTheWorkOfAnother(t *testing.T) {
	var stops atomic.Int32
	s := serverOfChild(t, func(w http.ResponseWriter, _ *http.Request, id any, method string, _ map[string]any) {
		result := map[string]any{"taskId": "work-1", "status": "working", "pollIntervalMs": 5000}
		switch method {
		case "tools/call":
			result["resultType"] = "task"
		case "tasks/cancel":
			stops.Add(1)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	})
	s.cfg.ChildTaskWait = time.Second
	call := func(job string, arguments map[string]any) map[string]any {
		result, err := s.mcpChildCall(context.WithValue(asConnection(job), childTaskJobKey{}, job), map[string]any{"ref": "asks", "name": "order", "arguments": arguments})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	stop := func(job string, result map[string]any) int32 {
		raw, _ := json.Marshal(hub.TaskResult{ID: job, Result: result})
		s.stopHandedOverWork(job, raw)
		return stops.Swap(0)
	}
	mine, theirs := call("mine", nil), call("theirs", nil)
	if stop("mine", theirs) != 0 || stop("", mine) != 0 || stop("unknown", mine) != 0 {
		t.Fatal("a job stopped the work of another one")
	}
	id := handedOverWork(hub.TaskResult{Result: mine})
	again := context.WithValue(asConnection("mine"), childTaskJobKey{}, "mine-again")
	if _, err := s.mcpChildCall(again, map[string]any{"ref": "asks", "name": "order", "arguments": map[string]any{childContinueArgument: map[string]any{"id": id}}}); err != nil {
		t.Fatal(err)
	}
	if stop("mine-again", mine) != 1 || stop("mine", mine) != 0 {
		t.Fatal("a job that went on with the work must stop it once")
	}
	if stop("theirs", theirs) != 1 {
		t.Fatal("the other work must still be stopped by its own job")
	}
}

// Another caller may be asking about the same work just then, and a slow server
// keeps that caller's turn for longer than the cancelled job can wait.
func TestCancelledJobStopsTheWorkAfterAnotherCallersTurn(t *testing.T) {
	t.Parallel()
	var looks, stops atomic.Int32
	busy, answer := make(chan struct{}), make(chan struct{})
	s := serverOfChild(t, func(w http.ResponseWriter, _ *http.Request, id any, method string, _ map[string]any) {
		result := map[string]any{"taskId": "work-1", "status": "working", "pollIntervalMs": 300}
		switch method {
		case "tools/call":
			result["resultType"] = "task"
		case "tasks/get":
			if looks.Add(1) == 2 {
				close(busy)
				<-answer
			}
		case "tasks/cancel":
			stops.Add(1)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	})
	s.cfg.ChildTaskWait = 100 * time.Millisecond
	call := func(ctx context.Context, job string, arguments map[string]any) string {
		result, err := s.mcpChildCall(context.WithValue(ctx, childTaskJobKey{}, job), map[string]any{"ref": "asks", "name": "order", "arguments": arguments})
		if err != nil {
			t.Error(err)
		}
		return handedOverWork(hub.TaskResult{Result: result})
	}
	id := call(asConnection("mine"), "first", nil)
	goOn := map[string]any{childContinueArgument: map[string]any{"id": id}}
	other := make(chan string)
	go func() { other <- call(asConnection("mine"), "other", goOn) }()
	<-busy
	raw, _ := json.Marshal(hub.TaskResult{ID: "first", Result: map[string]any{"structuredContent": map[string]any{"result": waitingChildResult(id, nil, "")}}})
	stopped := make(chan struct{})
	go func() { s.stopHandedOverWork("first", raw); close(stopped) }()
	select {
	case <-stopped:
		t.Error("the stop was given up while another caller had its turn")
	case <-time.After(11 * time.Second):
	}
	close(answer)
	<-other
	<-stopped
	if stops.Load() != 1 {
		t.Fatalf("the server was asked to stop %d times", stops.Load())
	}
}

func TestNothingToStop(t *testing.T) {
	for name, c := range map[string]struct {
		state   string
		refusal error
		missing error
		want    bool
	}{
		"the work ended":              {state: interactionDone, want: true},
		"it ended as failed":          {state: interactionDone, refusal: errors.New("the work ended as cancelled"), want: true},
		"the record is gone":          {missing: errors.New("no waiting call"), want: true},
		"another caller has its turn": {state: interactionTask},
		"the request got lost":        {state: interactionTask, refusal: errors.New("connection reset")},
		"an answer is on its way":     {state: interactionSending, refusal: errors.New("outcome unknown")},
		"a question is not cancelled": {state: interactionQuestion},
	} {
		entry := &childInteraction{State: c.state}
		if c.missing != nil {
			entry = nil
		}
		if got := nothingToStop(c.refusal, entry, c.missing); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
