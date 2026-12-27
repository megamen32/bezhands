package server

import (
	"context"
	"sync"
	"time"
)

// The queue dispatch supplies this marker after admitting the owner-bound
// Job. It is not accepted from MCP metadata or request arguments.
type childTaskJobKey struct{}

// childJobKept is how long a finished job may still be cancelled. The Hub takes
// a job for running until its answer arrives, so its cancellation can cross
// with the answer "still working".
const childJobKept = time.Minute

// childJobWatch ties a child call to its Hub Job: cancelling that job also stops
// the server's work, while a node that shuts down only lets go of it.
type childJobWatch struct {
	mu      sync.Mutex
	stopped bool
	left    func() // stops the work that the finished call left behind
	forget  func()
}

func (t *childInteractionTable) watch(ctx context.Context) *childJobWatch {
	job, _ := ctx.Value(childTaskJobKey{}).(string)
	w := &childJobWatch{forget: func() {}}
	if job != "" {
		w.forget = func() { t.watched.CompareAndDelete(job, w) }
		t.watched.Store(job, w)
	}
	return w
}

// end is called with what stops the unfinished work, or nil. A cancellation is
// seen either here or by stop, whichever comes second.
func (w *childJobWatch) end(left func()) {
	w.mu.Lock()
	stopped := w.stopped
	w.left = left
	w.mu.Unlock()
	if left != nil && !stopped {
		time.AfterFunc(childJobKept, w.forget)
		return
	}
	w.forget()
	if left != nil {
		left()
	}
}

func (t *childInteractionTable) stop(job string) {
	value, ok := t.watched.Load(job)
	if !ok {
		return
	}
	w := value.(*childJobWatch)
	w.mu.Lock()
	first, left := !w.stopped, w.left
	w.stopped = true
	w.mu.Unlock()
	if first && left != nil {
		w.forget()
		go left()
	}
}
