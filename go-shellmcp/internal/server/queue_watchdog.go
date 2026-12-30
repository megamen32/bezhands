package server

import (
	"context"
	"time"
)

// A long poll takes at most the queue timeout plus the 90 s HTTP deadline.
// Polling that stops starting new requests for this long is stuck (a wedged
// gate, a hung job start); the process exits and launchd/systemd restart it.
const queueStallLimit = 10 * time.Minute
const queueSuspendTolerance = 30 * time.Second

// queueStalled is the pure watchdog rule. Draining stops polling on purpose,
// so it gets a longer allowance before it too counts as stuck.
func queueStalled(lastBeat, now time.Time, draining bool) bool {
	limit := queueStallLimit
	if draining {
		limit = 3 * queueStallLimit
	}
	return now.Sub(lastBeat) > limit
}

// queueStallDecision discounts wall-clock jumps that were not accompanied by
// monotonic runtime. Such gaps indicate system suspend; rebase the heartbeat
// so ordinary post-resume polling has time to continue.
func queueStallDecision(lastBeat, previousObservation, now time.Time, monotonicElapsed time.Duration, draining bool) (stalled, reset bool) {
	wallElapsed := time.Duration(now.UnixNano() - previousObservation.UnixNano())
	if wallElapsed-monotonicElapsed > queueSuspendTolerance {
		return false, true
	}
	return queueStalled(lastBeat, now, draining), false
}

func (s *Server) queueWatchdog(ctx context.Context, onStall func()) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	previousObservation := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			monotonicElapsed := now.Sub(previousObservation)
			s.callbackMu.Lock()
			draining, closed := s.queueDraining, s.callbackClosed
			s.callbackMu.Unlock()
			if closed {
				return
			}
			lastBeat := time.Unix(s.queueLoopBeat.Load(), 0)
			stalled, reset := queueStallDecision(lastBeat, previousObservation, now, monotonicElapsed, draining)
			if reset {
				s.queueLoopBeat.Store(now.Unix())
			}
			previousObservation = now
			if stalled {
				onStall()
				return
			}
		}
	}
}
