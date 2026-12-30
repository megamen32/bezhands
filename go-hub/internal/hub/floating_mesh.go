package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"time"

	"github.com/megamen32/gptadmin/go-hub/internal/hub/floating"
)

const (
	floatingMessage = "floating-mcp-v1"
	// A request between Hubs carries at most 128 KiB.
	floatingRunBytes = 120 << 10
	floatingLook     = 100 * time.Millisecond
)

// floatingAsk is one question to another voting Hub; exactly one field is set.
type floatingAsk struct {
	Hello  bool            `json:"hello,omitempty"`
	Claim  *floating.Claim `json:"claim,omitempty"`
	Settle *floatingSettle `json:"settle,omitempty"`
	Run    *floatingRun    `json:"run,omitempty"`
	Look   *floatingLookup `json:"look,omitempty"`
}

type floatingSettle struct {
	Key   string `json:"key"`
	Token string `json:"token"`
	Left  bool   `json:"left"`
}

type floatingLookup struct {
	ID     string `json:"id"`
	Offset int    `json:"offset"`
	Cancel bool   `json:"cancel,omitempty"`
}

// floatingRun hands one call over. The other Hub takes the address and the
// headers from its own copy of the record, so no secret travels.
type floatingRun struct {
	ID        string         `json:"id"`
	Key       string         `json:"key,omitempty"`
	Name      string         `json:"name"`
	Revision  string         `json:"revision"`
	Scope     string         `json:"scope,omitempty"`
	Tool      string         `json:"tool,omitempty"` // empty: list the tools
	Arguments map[string]any `json:"arguments,omitempty"`

	birth floating.Birth // of the key; asked about before the call is handed over
}

type floatingReply struct {
	Node     string             `json:"node"`
	Print    string             `json:"key,omitempty"` // names the header key this Hub uses
	Answer   *floating.Answer   `json:"answer,omitempty"`
	RunID    string             `json:"run,omitempty"` // the call that holds the asked key
	Started  bool               `json:"started,omitempty"`
	Progress *floating.Progress `json:"progress,omitempty"`
}

func (s *Server) askFloating(ctx context.Context, peer string, ask floatingAsk) (floatingReply, error) {
	var reply floatingReply
	raw, err := s.ordered.sendMesh(ctx, peer, map[string]floatingAsk{floatingMessage: ask})
	if err != nil {
		return reply, err
	}
	if json.Unmarshal(raw, &reply) != nil || reply.Node != peer {
		return floatingReply{}, errors.New("the other Hub does not know floating MCP servers yet; update it")
	}
	return reply, nil
}

// answerFloating holds no lock of the Hub and touches no disk: a voter with a
// stalled disk must still answer. Only the present leader may claim or run.
func (s *Server) answerFloating(conn net.Conn, peer string, ask floatingAsk) {
	f := s.floating
	if f == nil {
		return
	}
	reply := floatingReply{Node: s.ordered.id}
	switch {
	case ask.Hello:
		reply.Print = floating.KeyPrint(s.cfg.OAuthClientSecret)
	case ask.Claim != nil:
		if !s.leads(peer) {
			return
		}
		answer := f.claims.Ask(*ask.Claim, s.now())
		reply.Answer = &answer
		if answer.Vote == floating.Held {
			reply.RunID, _ = f.runs.ByKey(ask.Claim.Key)
		}
	case ask.Settle != nil:
		f.claims.Settle(ask.Settle.Key, ask.Settle.Token, ask.Settle.Left, s.now())
	case ask.Run != nil:
		if !s.leads(peer) {
			return
		}
		run := *ask.Run
		reply.Started = f.runs.Start(f.ctx, run.ID, run.Key, func(ctx context.Context) ([]byte, bool) { return s.sendFloating(ctx, run).encoded() })
	case ask.Look != nil:
		if ask.Look.Cancel {
			f.runs.Cancel(ask.Look.ID)
		}
		ctx, stop := context.WithTimeout(f.ctx, floatingLook)
		defer stop()
		progress := f.runs.Wait(ctx, ask.Look.ID, ask.Look.Offset)
		reply.Progress = &progress
	}
	_, _ = conn.Write(orderedJSON(reply))
}

func (s *Server) leads(node string) bool {
	ctx, stop := context.WithTimeout(context.Background(), orderedWitnessTimeout)
	defer stop()
	_, leader, reason := s.ordered.liveElection(ctx)
	return reason == "" && leader == node
}

// floatingVoters lists the other voting Hubs, present or not. A Hub without a
// mesh is alone.
func (s *Server) floatingVoters(ctx context.Context) (others []string, away map[string]bool, err error) {
	if s.ordered.mesh == nil {
		return nil, nil, s.ordered.writable()
	}
	group, leader, reason := s.ordered.liveElection(ctx)
	switch {
	case reason != "":
		return nil, nil, errors.New("the network has no confirmed leading Hub right now: " + reason)
	case leader != s.ordered.id:
		return nil, nil, errors.New("this Hub does not lead the network; call through the common address")
	}
	for _, id := range group.ids {
		if id != s.ordered.id {
			others = append(others, id)
		}
	}
	return others, group.dead, nil
}

// followFloating watches a run on another Hub to its end. lost means that the
// Hub stopped answering, so nobody knows how the run ended.
func (s *Server) followFloating(ctx context.Context, node, id string) (outcome floatingOutcome, lost bool) {
	const patience = 30 * time.Second
	var data []byte
	pause, answered := 20*time.Millisecond, time.Now()
	for {
		attempt, stop := context.WithTimeout(s.floating.ctx, 3*time.Second)
		reply, err := s.askFloating(attempt, node, floatingAsk{Look: &floatingLookup{ID: id, Offset: len(data), Cancel: ctx.Err() != nil}})
		stop()
		switch {
		case s.floating.ctx.Err() != nil:
			return floatingOutcome{}, true
		case err != nil || reply.Progress == nil:
			if time.Since(answered) > patience {
				return floatingOutcome{}, true
			}
		case reply.Progress.State == floating.Absent:
			return floatingOutcome{State: floatingNotSent, Problem: "the other Hub did not start the call"}, false
		case reply.Progress.State == floating.Done:
			answered = time.Now()
			if data = append(data, reply.Progress.Data...); len(data) < reply.Progress.Total && len(reply.Progress.Data) > 0 {
				continue
			}
			if json.Unmarshal(data, &outcome) != nil {
				return floatingOutcome{}, true
			}
			return outcome, false
		default:
			answered = time.Now()
		}
		time.Sleep(pause)
		pause = min(2*pause, time.Second)
	}
}
