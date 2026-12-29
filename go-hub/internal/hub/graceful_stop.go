package hub

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// A planned stop must not close the entrance. PID 1 keeps the listening socket,
// so a connection that nobody accepts is not refused: it waits, and behind a
// member that answers for the public address everybody waits with it. The node
// therefore goes on serving while it finishes long work and closes the listener
// only for the last short step.
const (
	// stopQuiet is how long new connections may wait for the successor. A proxy
	// in front gives up after three seconds.
	stopQuiet = time.Second
	// stopFinish bounds the last step, when the listener no longer accepts.
	stopFinish = 5 * time.Second
)

// stopPlan divides the grace: requests in progress, then the executor (it gets
// what is left), then the last step.
func stopPlan(grace time.Duration) (requests, finish time.Duration) {
	return grace / 3, min(stopFinish, grace/4)
}

// ExecutorGrace is what a stop that began at the given time leaves to running
// commands. No grace at all still means that they are cancelled at once.
func ExecutorGrace(grace time.Duration, began int64, now time.Time) time.Duration {
	if grace <= 0 || began == 0 {
		return grace
	}
	_, finish := stopPlan(grace)
	return max(grace-now.Sub(time.Unix(0, began))-finish, time.Millisecond)
}

// activeRequests follows which connections serve a request.
type activeRequests struct {
	mu     sync.Mutex
	active map[net.Conn]bool
	before map[net.Conn]bool // serving since before the stop
	done   chan struct{}
}

func (a *activeRequests) observe(conn net.Conn, state http.ConnState) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if state == http.StateActive {
		if a.active == nil {
			a.active = map[net.Conn]bool{}
		}
		a.active[conn] = true
		return
	}
	delete(a.active, conn)
	if a.before[conn] {
		delete(a.before, conn)
		if len(a.before) == 0 {
			close(a.done)
		}
	}
}

// finished is closed once every request that is in progress now has ended.
// Later ones do not count: on a busy node there is always one more. Neither do
// those that an earlier call already waited for in vain.
func (a *activeRequests) finished() <-chan struct{} {
	a.mu.Lock()
	defer a.mu.Unlock()
	waited := a.before
	a.done, a.before = make(chan struct{}), map[net.Conn]bool{}
	for conn := range a.active {
		if !waited[conn] {
			a.before[conn] = true
		}
	}
	if len(a.before) == 0 {
		close(a.done)
	}
	return a.done
}

// linkCalls counts the calls that arrived over the connection to the writer.
// Each is replayed against this node's own listener.
type linkCalls struct {
	mu      sync.Mutex
	refused bool
	running int
	idle    chan struct{}
}

func (l *linkCalls) begin() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.refused {
		return false
	}
	l.running++
	return true
}

func (l *linkCalls) end() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.running--; l.running == 0 && l.idle != nil {
		close(l.idle)
		l.idle = nil
	}
}

// settled returns a channel that closes when no accepted call is running.
func (l *linkCalls) settled() <-chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.idleLocked()
}

func (l *linkCalls) idleLocked() <-chan struct{} {
	idle := make(chan struct{})
	if l.running == 0 {
		close(idle)
	} else {
		l.idle = idle
	}
	return idle
}

// refuse turns new calls away and returns a channel that closes when the
// accepted ones have been answered.
func (l *linkCalls) refuse() <-chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.refused = true
	return l.idleLocked()
}

// stopServing ends a planned stop: requests in progress first, then the embedded
// executor, then the listeners. Only the last step leaves new connections to
// the successor, and what still waits for a command is told its task ID.
func (s *Server) stopServing(active *activeRequests, stopExecutor func(), servers ...*http.Server) {
	grace := s.cfg.ShutdownGrace
	if grace <= 0 {
		grace = 10 * time.Second
	}
	requests, finish := stopPlan(grace)
	finished := active.finished()
	// Idle executors reconnect at once instead of holding the stop for a whole
	// long poll.
	s.mu.Lock()
	s.pollGeneration++
	s.cond.Broadcast()
	s.mu.Unlock()

	reopen := time.AfterFunc(stopQuiet, s.reopenHandoffListener)
	select {
	case <-finished:
	case <-time.After(requests):
	}
	reopen.Stop()
	if stopExecutor != nil {
		s.settleLateCalls(active)
		reopen = time.AfterFunc(stopQuiet, s.reopenHandoffListener)
		s.closeLocalQueue()
		stopExecutor()
		reopen.Stop()
	}

	s.mu.Lock()
	s.stoppingPolls = true
	s.cond.Broadcast()
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), finish)
	defer cancel()
	answered := s.linkCalls.refuse()
	select {
	case <-answered:
	default:
		// Such a call may still wait to be accepted by this listener.
		s.reopenHandoffListener()
		select {
		case <-answered:
		case <-ctx.Done():
		}
	}
	for _, server := range servers {
		if server == nil {
			continue
		}
		if err := server.Shutdown(ctx); err != nil {
			if !errors.Is(err, context.DeadlineExceeded) {
				log.Printf("listener close: %v", err)
			}
			_ = server.Close()
		}
	}
}

// settleLateCalls lets the calls that came while the stop waited for earlier
// ones reach the executor while it still takes work. Newer connections wait for
// the successor meanwhile. Whoever is still not served after stopQuiet is told
// that its command did not start.
func (s *Server) settleLateCalls(active *activeRequests) {
	ctx, cancel := context.WithTimeout(context.Background(), stopQuiet)
	defer cancel()
	settled := s.linkCalls.settled()
	select {
	case <-settled:
	default:
		// Such a call may still wait to be accepted by this listener.
		s.reopenHandoffListener()
		select {
		case <-settled:
		case <-ctx.Done():
		}
	}
	if s.handoff != nil {
		_ = s.handoff.listener.Pause(ctx)
	}
	s.mu.Lock()
	s.pollGeneration++
	s.cond.Broadcast()
	s.mu.Unlock()
	select {
	case <-active.finished():
	case <-ctx.Done():
	}
}

// closeLocalQueue takes no more commands for the embedded executor and waits
// until it has picked up those already accepted: a queued command is held only
// in memory and would end with this process, while its caller reads on.
func (s *Server) closeLocalQueue() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.localQueueClosed = true
	for deadline := time.Now().Add(stopQuiet); s.localQueuedLocked() && time.Now().Before(deadline); {
		waitCond(s.cond, 20*time.Millisecond)
	}
}

func (s *Server) localQueuedLocked() bool {
	for target := range s.localExecutors {
		if len(s.shellQueues[strings.TrimPrefix(target, "shell:")]) > 0 {
			return true
		}
	}
	return false
}

// restartRefusalLocked answers a command that this process can no longer hand to
// its executor. Nothing has run, so the caller may send it again.
func (s *Server) restartRefusalLocked(server string) map[string]any {
	if !s.stoppingPolls && !(s.localQueueClosed && s.localExecutors["shell:"+server] != nil) {
		return nil
	}
	refusal := unavailableExecutorQueue(nodeRestartDetail)
	refusal["server_id"], refusal["detail"] = "shell:"+server, nodeRestartDetail
	return refusal
}

const nodeRestartDetail = "the node restarts now; the command did not start, send it again"

// pollWindowLocked is how long an idle poll may wait. The signal of a planned
// stop reaches only the polls that already wait; one that was accepted before
// the stop and begins to wait after it would hold the stop for a whole long poll.
func (s *Server) pollWindowLocked(window time.Duration) time.Duration {
	if s.pollGeneration > 0 {
		return min(window, stopQuiet)
	}
	return window
}

// reopenHandoffListener accepts again after a planned handoff paused it: the
// stop takes longer than new connections can wait.
func (s *Server) reopenHandoffListener() {
	if s.handoff != nil {
		_ = s.handoff.listener.Resume()
	}
}
