package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// NodeDrainCounters is the drain readiness view of locally owned work.
type NodeDrainCounters struct {
	ActiveSubmissions    int `json:"active_submissions"`
	ActiveCallbacks      int `json:"active_callbacks"`
	UnfinishedExecutions int `json:"unfinished_executions"`
	OutboxPending        int `json:"outbox_pending"`
}

func (c NodeDrainCounters) allZero() bool {
	return c.ActiveSubmissions == 0 && c.ActiveCallbacks == 0 && c.UnfinishedExecutions == 0 && c.OutboxPending == 0
}

// NodeDrainStatus is the owner-facing drain state. ready_to_stop is only true
// while draining once no gated submission, executor callback, locally owned
// task or undelivered outbox entry remains, apart from a command in a separate
// worker, which goes on during the stop. A receipt whose delivery keeps
// failing stays durable in the outbox with its retry schedule and is left to
// the successor: it no longer counts after a few failed deliveries, or once
// its file is a bounded time old.
type NodeDrainStatus struct {
	LocalExecutorGate bool              `json:"local_executor_gate"`
	Draining          bool              `json:"draining"`
	Reason            string            `json:"reason"`
	ReadyToStop       bool              `json:"ready_to_stop"`
	Since             string            `json:"since,omitempty"`
	Counters          NodeDrainCounters `json:"counters"`
	BlockingMachines  map[string]int    `json:"blocking_machines,omitempty"`
	TimedOut          bool              `json:"timed_out,omitempty"`
}

// NodeRuntimeCounters lets drain read the in-process executor's in-flight
// callbacks and undelivered outbox depth without importing the executor.
type NodeRuntimeCounters interface {
	ActiveCallbacks() int
	OutboxPending() int
}

// A ready drain remains fenced for the planned stop. Only waiting for
// readiness has a deadline; it must not depend on the manager staying alive.
const nodeDrainWaitLimit = 15 * time.Second

func drainWaitExpired(since, now time.Time, ready bool) bool {
	return !since.IsZero() && !ready && !now.Before(since.Add(nodeDrainWaitLimit))
}

const nodeDrainRetryDetail = "node is draining; retry after drain completes"

// A permit belongs to one already admitted internal workflow. It carries no
// authorization; every action still passes its normal policy and ACL checks.
type nodeSubmissionPermit struct {
	server   *Server
	released atomic.Bool
	once     sync.Once
	release  func()
}

func (p *nodeSubmissionPermit) close() {
	p.once.Do(func() { p.released.Store(true); p.release() })
}

func (s *Server) beginWorkflowSubmission() (*nodeSubmissionPermit, bool) {
	return s.beginNodeSubmissionPermit("webhook", "dispatch")
}

// A direct request holds one admission across approval and task persistence.
// Nested dispatch reuses that admission instead of racing a second drain check.
func (s *Server) beginNodeSubmissionPermit(target, tool string) (*nodeSubmissionPermit, bool) {
	release, ok := s.beginNodeSubmission(target, tool)
	if !ok {
		return nil, false
	}
	return &nodeSubmissionPermit{server: s, release: release}, true
}

func (s *Server) beginPermittedNodeSubmission(target, tool string, permits ...*nodeSubmissionPermit) (func(), bool) {
	if len(permits) == 1 && permits[0] != nil && permits[0].server == s && !permits[0].released.Load() {
		return func() {}, true
	}
	return s.beginNodeSubmission(target, tool)
}

// EnableNodeDrain flips the node into draining state. It is idempotent: a
// second call only updates the reason and never moves the drain start time.
func (s *Server) EnableNodeDrain(reason string) {
	s.drainMu.Lock()
	defer s.drainMu.Unlock()
	if !s.nodeDrainActive {
		s.nodeDrainActive = true
		s.nodeDrainReady, s.nodeDrainTimedOut = false, false
		s.nodeDrainBlockers = NodeDrainStatus{}
		s.nodeDrainSince = time.Now()
		since := s.nodeDrainSince
		s.nodeDrainTimer = time.AfterFunc(nodeDrainWaitLimit, func() {
			s.drainMu.Lock()
			defer s.drainMu.Unlock()
			if s.nodeDrainSince == since {
				s.expireNodeDrainLocked(time.Now())
			}
		})
	}
	s.nodeDrainReason = reason
	s.mu.Lock()
	hook := s.nodeRuntime
	s.drainingPolls = true
	s.cond.Broadcast()
	s.mu.Unlock()
	if gate, ok := hook.(interface{ SetQueueDraining(bool) }); ok {
		gate.SetQueueDraining(true)
	}
	s.stageLocalDrain(hook)
	if gate, ok := hook.(interface{ SetQueueDrainPending(bool) }); ok {
		gate.SetQueueDrainPending(s.nodeDrainSubmissions > 0 || s.unfinishedExecutionCount() > 0)
	}
}

func (s *Server) expireNodeDrainLocked(now time.Time) {
	if s.nodeDrainActive && drainWaitExpired(s.nodeDrainSince, now, s.nodeDrainReady) {
		s.cancelNodeDrainLocked(true)
	}
}

// CancelNodeDrain returns the node to normal admission.
func (s *Server) CancelNodeDrain() {
	s.drainMu.Lock()
	defer s.drainMu.Unlock()
	s.cancelNodeDrainLocked(false)
}

func (s *Server) cancelNodeDrainLocked(timedOut bool) {
	if s.nodeDrainTimer != nil {
		s.nodeDrainTimer.Stop()
		s.nodeDrainTimer = nil
	}
	s.nodeDrainActive, s.nodeDrainReady, s.nodeDrainTimedOut = false, false, timedOut
	if !timedOut {
		s.nodeDrainReason = ""
		s.nodeDrainSince = time.Time{}
	}
	s.mu.Lock()
	hook := s.nodeRuntime
	s.drainingPolls = false
	s.cond.Broadcast()
	s.mu.Unlock()
	if gate, ok := hook.(interface{ SetQueueDraining(bool) }); ok {
		gate.SetQueueDraining(false)
	}
}

// NodeDrainStatus reports the current drain state and readiness counters.
func (s *Server) NodeDrainStatus() NodeDrainStatus {
	s.drainMu.Lock()
	defer s.drainMu.Unlock()
	submissions := s.nodeDrainSubmissions
	count, machines := s.unfinishedExecutionSnapshot()
	counters := NodeDrainCounters{ActiveSubmissions: submissions, UnfinishedExecutions: count}
	s.mu.Lock()
	hook := s.nodeRuntime
	s.mu.Unlock()
	counters.ActiveCallbacks, counters.OutboxPending = s.nodeRuntimeCounterValues()
	if s.nodeDrainActive && !counters.allZero() {
		s.nodeDrainReady = false
		s.nodeDrainBlockers = NodeDrainStatus{Counters: counters, BlockingMachines: machines}
	}
	s.expireNodeDrainLocked(time.Now())
	draining := s.nodeDrainActive
	ready := draining && counters.allZero()
	if ready {
		s.nodeDrainReady = true
	}
	if gate, ok := hook.(interface{ SetQueueDrainPending(bool) }); ok {
		gate.SetQueueDrainPending(draining && (submissions > 0 || count > 0))
	}
	if held := s.nodeDrainBlockers; s.nodeDrainTimedOut && !held.Counters.allZero() {
		counters, machines = held.Counters, held.BlockingMachines
	}
	_, localGate := hook.(interface{ SetQueueDraining(bool) })
	return NodeDrainStatus{LocalExecutorGate: localGate, Draining: draining, Reason: s.nodeDrainReason,
		Since: drainTimestamp(s.nodeDrainSince), ReadyToStop: ready, Counters: counters,
		BlockingMachines: machines, TimedOut: s.nodeDrainTimedOut}
}

func drainTimestamp(when time.Time) string {
	if when.IsZero() {
		return ""
	}
	return when.Format(time.RFC3339)
}

func (s *Server) nodeRuntimeCounterValues() (callbacks, outbox int) {
	s.mu.Lock()
	hook := s.nodeRuntime
	s.mu.Unlock()
	if hook == nil {
		return 0, 0
	}
	return hook.ActiveCallbacks(), hook.OutboxPending()
}

// SetNodeRuntimeCounters wires the in-process executor so drain can observe
// its callbacks and outbox. The combined node binary calls this before serving.
func (s *Server) SetNodeRuntimeCounters(counters NodeRuntimeCounters) {
	s.drainMu.Lock()
	defer s.drainMu.Unlock()
	if gate, ok := counters.(interface{ SetQueueDraining(bool) }); ok {
		gate.SetQueueDraining(s.nodeDrainActive)
	}
	if gate, ok := counters.(interface{ SetQueueDrainPending(bool) }); ok {
		gate.SetQueueDrainPending(s.nodeDrainActive && (s.nodeDrainSubmissions > 0 || s.unfinishedExecutionCount() > 0))
	}
	s.mu.Lock()
	s.nodeRuntime = counters
	s.restoreLocalDrainLocked(counters)
	s.mu.Unlock()
}

// detachedCommands asks the in-process executor which commands run in a
// separate worker. They outlive a planned stop, so a drain does not wait for
// them. An executor without such workers names none.
func (s *Server) detachedCommands() map[string]bool {
	s.mu.Lock()
	hook := s.nodeRuntime
	s.mu.Unlock()
	if executor, ok := hook.(interface{ DetachedCommands() map[string]bool }); ok {
		return executor.DetachedCommands()
	}
	return nil
}

// unfinishedExecutionCount counts locally owned non-terminal shell and relay
// tasks, mirroring the task store's kinds ('shell','relay') with done=0.
func (s *Server) unfinishedExecutionCount() int {
	count, _ := s.unfinishedExecutionSnapshot()
	return count
}

func (s *Server) unfinishedExecutionSnapshot() (int, map[string]int) {
	detached := s.detachedCommands()
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	machines := map[string]int{}
	ownerID := ""
	if s.taskOwner != nil {
		ownerID = s.taskOwner.id
	}
	for _, job := range s.shellJobs {
		if job != nil && !taskTerminal(job.Status) && s.drainOwnedLocallyLocked(job.OwnerID, ownerID) && !detached[job.ID] && !job.rootStored && !s.durablePendingShellLocked(job) {
			count++
			machines["shell:"+job.Server]++
		}
	}
	for _, job := range s.relayJobs {
		// A never-dispatched schema read has no running executor or business
		// side effect. Keep its durable receipt, but do not fence deployment
		// on catalog discovery. Started, unknown and tools/call still fence.
		queuedDiscovery := job != nil && (job.Method == "tools/list" || job.Method == childSchemaMethod) && job.Status == "queued" &&
			job.StartedAt == 0 && job.DoneAt == 0 && job.Result == nil && job.Error == nil && job.ParentTaskID == ""
		if job != nil && !taskTerminal(job.Status) && !queuedDiscovery && s.drainOwnedLocallyLocked(job.OwnerID, ownerID) {
			count++
			machines[job.AgentID]++
		}
	}
	return count, machines
}

// drainOwnedLocallyLocked avoids the alive-check I/O of taskOwnedElsewhereLocked:
// records without an owner or owned by this process count, records owned by
// another live hub never block this node's drain.
func (s *Server) drainOwnedLocallyLocked(ownerID, localOwnerID string) bool {
	return ownerID == "" || localOwnerID == "" || ownerID == localOwnerID
}

// nodeDrainBlocked reports whether admission is currently closed.
func (s *Server) nodeDrainBlocked() bool {
	s.drainMu.Lock()
	defer s.drainMu.Unlock()
	s.expireNodeDrainLocked(time.Now())
	return s.nodeDrainActive
}

// beginNodeSubmission atomically admits one gated submission. The drain check
// and the in-flight increment share one lock, so a submission admitted before
// EnableNodeDrain always holds ready_to_stop open until it is released.
// Receipt and local Hub reads pass through; executor reads are gated because
// they also create queued work and must not enter after the drain fence.
func (s *Server) beginNodeSubmission(target, toolName string) (func(), bool) {
	if nodePeerJobTool(toolName) || ((target == "hub" || target == "control:hub") && isReadOnlyTool(target, toolName)) {
		return func() {}, true
	}
	s.drainMu.Lock()
	defer s.drainMu.Unlock()
	s.expireNodeDrainLocked(time.Now())
	if s.nodeDrainActive {
		return nil, false
	}
	s.nodeDrainSubmissions++
	return func() {
		s.drainMu.Lock()
		s.nodeDrainSubmissions--
		s.drainMu.Unlock()
	}, true
}

// writeNodeDrainFailure rejects a gated submission with 503 and retryable
// semantics. /mcp keeps the node peer failure envelope (-32000 with data);
// every other consumer gets the plain retryable JSON body.
func (s *Server) writeNodeDrainFailure(w http.ResponseWriter, endpoint string, body []byte, target, origin string) {
	payload := map[string]any{"detail": nodeDrainRetryDetail, "retryable": true, "executed": false, "owner_target": target, "owner_endpoint": origin}
	if endpoint == "/mcp" {
		var envelope map[string]json.RawMessage
		_ = json.Unmarshal(body, &envelope)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"jsonrpc": "2.0", "id": envelope["id"],
			"error": map[string]any{"code": -32000, "message": nodeDrainRetryDetail, "data": payload}})
		return
	}
	writeJSON(w, http.StatusServiceUnavailable, payload)
}

func (s *Server) nodeDrainHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, s.NodeDrainStatus())
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"detail": "POST or GET required"})
		return
	}
	var req struct {
		Action string `json:"action"`
		Reason string `json:"reason"`
	}
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"detail": err.Error()})
		return
	}
	switch strings.TrimSpace(req.Action) {
	case "begin":
		s.EnableNodeDrain(req.Reason)
	case "status":
	case "cancel":
		s.CancelNodeDrain()
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"detail": "action must be one of begin, status, cancel"})
		return
	}
	writeJSON(w, http.StatusOK, s.NodeDrainStatus())
}
