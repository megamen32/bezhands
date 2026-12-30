package hub

import (
	"context"
	"log"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

const (
	// orderedStatePatience is how long the coordinator may be unable to touch
	// its state and still be offered to its peers. A loaded disk delays one
	// commit for seconds, a stopped one holds every request that reaches it.
	orderedStatePatience = 5 * time.Second
	stateLockInterval    = 100 * time.Millisecond
	// stateLockGrace is an ordinary wait, not worth holding a request back.
	stateLockGrace = 250 * time.Millisecond
)

// lockWatch knows since when the state locks could not be taken.
type lockWatch struct {
	since atomic.Pointer[time.Time]
	name  atomic.Pointer[string]
	// end stops a process whose locks will never come free. Only tests replace it.
	end func(stacks string)
}

// wanted names the lock that is being taken now.
func (w *lockWatch) wanted(name string) { w.name.Store(&name) }

func (w *lockWatch) waited(now time.Time) time.Duration {
	if since := w.since.Load(); since != nil {
		return now.Sub(*since)
	}
	return 0
}

func (w *lockWatch) stalled(now time.Time) bool { return w.waited(now) > orderedStatePatience }

// watch takes the locks in turn, forever. The attempt that does not come back
// is the measurement, so at most one goroutine waits for a stopped disk.
func (w *lockWatch) watch(ctx context.Context, interval time.Duration, take func()) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		started := time.Now()
		w.since.Store(&started)
		alarm := time.AfterFunc(orderedStatePatience, w.reportStall)
		deadlock := time.AfterFunc(orderedHangRestart, func() { w.endDeadlock(ctx, &started) })
		take()
		w.since.Store(nil)
		deadlock.Stop()
		if !alarm.Stop() {
			log.Printf("ordered state is usable again after %s", time.Since(started).Round(time.Second))
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// reportStall says once per stall which lock is held and what waits for the
// disk, while it still does: afterwards nothing shows who held it.
func (w *lockWatch) reportStall() {
	name := "unknown"
	if wanted := w.name.Load(); wanted != nil {
		name = *wanted
	}
	log.Printf("ordered state is held: lock=%s for over %s, waiting for the disk: %s",
		name, orderedStatePatience, strings.Join(diskWaiters(allStacks()), "; "))
}

func allStacks() string {
	stacks := make([]byte, 4<<20)
	return string(stacks[:runtime.Stack(stacks, true)])
}

// endDeadlock restarts a node whose requests wait for each other. While a file
// operation is under way the disk is to blame, and a restart would only add to
// its load.
func (w *lockWatch) endDeadlock(ctx context.Context, started *time.Time) {
	if ctx.Err() != nil || w.since.Load() != started {
		return
	}
	stacks := allStacks()
	if ctx.Err() != nil || w.since.Load() != started {
		return
	}
	if len(diskWaiters(stacks)) > 0 || waitsForFile(stacks) {
		time.AfterFunc(time.Minute, func() { w.endDeadlock(ctx, started) })
		return
	}
	if w.end != nil {
		w.end(stacks)
		return
	}
	log.Fatalf("ordered state is held for over %s and nothing waits for the disk; this process ends to be started again:\n%s", orderedHangRestart, stacks)
}

// waitsForFile finds a call into the kernel for a file, whoever made it, that
// has not come back for at least a minute.
func waitsForFile(stacks string) bool {
	for _, goroutine := range strings.Split(stacks, "\n\n") {
		header, frames, _ := strings.Cut(goroutine, "\n")
		if strings.Contains(header, "[syscall, ") && !strings.Contains(frames, "os.(*Process)") &&
			(strings.HasPrefix(frames, "syscall.") || strings.Contains(frames, "\nos.") || strings.Contains(frames, "\nsyscall.")) {
			return true
		}
	}
	return false
}

const hubFrame = "github.com/megamen32/gptadmin/go-hub/internal/hub"

// diskWaiters lists the callers inside an fsync, innermost Hub functions first,
// from the text of runtime.Stack. It keeps function names only, no arguments.
func diskWaiters(stacks string) []string {
	var callers []string
	for _, goroutine := range strings.Split(stacks, "\n\n") {
		header, frames, _ := strings.Cut(goroutine, "\n")
		if !strings.Contains(header, "[syscall") || !strings.Contains(strings.ToLower(frames), "sync(") {
			continue
		}
		var chain []string
		for _, line := range strings.Split(frames, "\n") {
			if call, ok := strings.CutPrefix(line, hubFrame); ok && len(chain) < 4 {
				if end := strings.LastIndexByte(call, '('); end > 0 {
					call = call[:end]
				}
				chain = append(chain, strings.TrimLeft(call, "./"))
			}
		}
		if caller := strings.Join(chain, " < "); caller != "" && !slices.Contains(callers, caller) {
			callers = append(callers, caller)
		}
	}
	return callers
}

// takeStateLocks visits the locks that are held across a disk write and that
// an ordinary request needs.
func (s *Server) takeStateLocks() {
	if s.ordered != nil {
		s.stateLocks.wanted("records")
		s.ordered.Settle()
	}
	s.stateLocks.wanted("rights")
	s.authMu.RLock()
	s.authMu.RUnlock() //nolint:staticcheck // only whether it can be taken matters
	s.stateLocks.wanted("tasks")
	s.mu.Lock()
	s.mu.Unlock() //nolint:staticcheck
}

type stallAnswer int

const (
	stallPass stallAnswer = iota
	stallHold
	stallRefuse
)

// stallDecision answers a routed request that found the state locks held for
// lockWait after waiting itself for spent. Nothing has run yet: a request that
// would only wait for a stopped disk is refused while the caller can repeat it.
func stallDecision(lockWait, spent, grace, patience time.Duration) stallAnswer {
	switch {
	case lockWait <= grace:
		return stallPass
	case spent >= patience:
		return stallRefuse
	default:
		return stallHold
	}
}

// writableDestination is the last check before a routed request runs here. It
// uses only finished authority, so it outlasts a commit instead of refusing.
func (s *Server) writableDestination(ctx context.Context) bool {
	if s.requireSequencePromotion() != nil {
		return false
	}
	started := time.Now()
	ctx, cancel := context.WithDeadline(ctx, started.Add(orderedStatePatience))
	defer cancel()
	for {
		now := time.Now()
		switch stallDecision(s.stateLocks.waited(now), now.Sub(started), stateLockGrace, orderedStatePatience) {
		case stallRefuse:
			return false
		case stallPass:
			observation, _ := s.localAdmission(ctx)
			return observation.Writable
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(10 * time.Millisecond):
		}
	}
}
