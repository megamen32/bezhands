package hub

import (
	"context"
	"log"
	"time"

	meshcore "github.com/megamen32/mesh-core/bindings/go"
)

const (
	// orderedYieldAfter is longer than any pause of a disk that is merely
	// loaded: until then a change of coordinator costs more than the wait.
	orderedYieldAfter = 10 * time.Second
	// orderedYieldHold keeps the role away after the last sign of a stopped
	// disk. Such pauses come in series, and each return would be another change.
	orderedYieldHold = 5 * time.Minute
	// A disk that stops again soon after the role came back is a series that
	// outlasts the hold, so each next one doubles it, up to this.
	orderedYieldLongest = time.Hour
	orderedYieldRenew   = 10 * time.Second
	orderedYieldPoll    = 500 * time.Millisecond
	// A process that hangs as a whole cannot withdraw. The mesh daemon takes its
	// role after orderedYieldAfter of silence and, as nothing here waits for a
	// disk, restarts a process that stays silent for orderedHangRestart.
	orderedReadyEvery  = 2 * time.Second
	orderedHangRestart = 5 * time.Minute
)

// roleYield remembers when this node last asked the mesh to do without it.
type roleYield struct {
	asked time.Time
	hold  time.Duration
}

// step gives up the role while the state locks have been held for too long.
// The mesh view stays the only fencing decision; this only informs it.
func (y *roleYield) step(ctx context.Context, mesh *meshcore.Client, waited time.Duration, now time.Time) {
	if waited <= orderedYieldAfter || now.Sub(y.asked) < orderedYieldRenew {
		return
	}
	calm := now.Sub(y.asked)
	first := calm > y.hold
	switch {
	case y.asked.IsZero() || calm > y.hold+orderedYieldLongest:
		y.hold = orderedYieldHold
	case first:
		y.hold = min(2*y.hold, orderedYieldLongest)
	}
	y.asked = now
	// Ask before writing to the log, which may share the stopped disk.
	err := mesh.Withdraw(ctx, y.hold)
	switch {
	case err != nil:
		log.Printf("local state blocked for %s, but the mesh daemon did not take the coordinator role away: %v", waited.Round(time.Second), err)
	case first:
		log.Printf("local state blocked for %s; this node takes no coordinator role for %s after the disk returns", waited.Round(time.Second), y.hold)
	}
}

// yieldStalledRole must not touch any state: it runs while the state is stuck.
func (s *Server) yieldStalledRole(ctx context.Context) {
	ticker := time.NewTicker(orderedYieldPoll)
	defer ticker.Stop()
	var yield roleYield
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.taskRuntimeStop:
			return
		case now := <-ticker.C:
			// After standing still itself this process keeps the role away as
			// long as after a stopped disk: such pauses come in series too.
			yield.step(ctx, s.ordered.mesh, max(s.stateLocks.waited(now), now.Sub(last)), now)
			last = now
			if yield.asked.Equal(now) {
				// Another node may lead before this one can look around again.
				s.rightsUnconfirmed.Store(true)
			}
		}
	}
}
