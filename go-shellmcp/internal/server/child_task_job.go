package server

import (
	"context"
	"encoding/json"
	"slices"
	"sync/atomic"
	"time"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/hub"
)

// The queue dispatch supplies this marker after admitting the owner-bound
// Job. It is not accepted from MCP metadata or request arguments.
type childTaskJobKey struct{}

// watch ties a child call to its Hub Job: cancelling that job also stops the
// server's work, while a node that shuts down only lets go of it.
func (t *childInteractionTable) watch(ctx context.Context) (*atomic.Bool, func()) {
	stopped := &atomic.Bool{}
	job, _ := ctx.Value(childTaskJobKey{}).(string)
	if job == "" {
		return stopped, func() {}
	}
	t.watched.Store(job, stopped)
	return stopped, func() { t.watched.Delete(job) }
}

func (t *childInteractionTable) stop(job string) {
	if stopped, ok := t.watched.Load(job); ok {
		stopped.(*atomic.Bool).Store(true)
	}
}

// stopHandedOverWork stops the work that a cancelled job left going on. The Hub
// drops its own message once it has the result, so this starts from the result:
// the saved record behind its id outlives a restart and an absent Hub. The id is
// only a pointer, the record itself names the jobs that may use it. A node that
// dies right after the Hub's reply does not get here again.
func (s *Server) stopHandedOverWork(job string, done []byte) {
	var payload hub.TaskResult
	if json.Unmarshal(done, &payload) != nil {
		return
	}
	id := handedOverWork(payload)
	entry, err := s.readChildInteraction(id)
	if err != nil || !slices.Contains(entry.Jobs, job) {
		return
	}
	agent, err := s.supervisor.Agent(entry.Ref)
	if err != nil {
		return
	}
	// Somebody may be waiting for this work right now, and lets it go in time.
	ctx, cancel := context.WithTimeout(context.Background(), s.childTaskWait()+10*time.Second)
	defer cancel()
	childCall{s: s, agent: agent, tool: entry.Tool, scope: entry.Scope, caller: entry.Caller}.stopWork(ctx, id)
}

// handedOverWork reads that id from the result of a job.
func handedOverWork(done hub.TaskResult) string {
	raw, _ := json.Marshal(done.Result)
	var result struct {
		StructuredContent struct{ Result map[string]any } `json:"structuredContent"`
	}
	_ = json.Unmarshal(raw, &result)
	return continuedAs(result.StructuredContent.Result)
}
