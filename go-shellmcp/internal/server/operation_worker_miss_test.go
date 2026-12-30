//go:build linux || darwin || windows

package server

import (
	"testing"
	"time"
)

// A slow start of one worker leaves the next commands their own process; only
// a supervisor that fails again and again sends commands inside the executor.
func TestOnlyRepeatedWorkerMissesPauseTheWorker(t *testing.T) {
	s := &Server{}
	for range detachedWorkerMissLimit - 1 {
		s.missDetachedWorker("job")
		if s.detachedWorkerPausedTo.Load() != 0 {
			t.Fatal("one worker that did not start took the protection from the next command")
		}
	}
	s.missDetachedWorker("job")
	if until := time.Unix(s.detachedWorkerPausedTo.Load(), 0); time.Until(until) < detachedWorkerPause-time.Minute {
		t.Fatalf("a supervisor failing every time still delays each command: paused until %v", until)
	}
}
