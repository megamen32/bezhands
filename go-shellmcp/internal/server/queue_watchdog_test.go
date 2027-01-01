package server

import (
	"testing"
	"time"
)

func TestQueueStalled(t *testing.T) {
	now := time.Now()
	if queueStalled(now.Add(-time.Minute), now, false) {
		t.Fatal("recent poll is not a stall")
	}
	if !queueStalled(now.Add(-11*time.Minute), now, false) {
		t.Fatal("11 min without a poll is a stall")
	}
	if queueStalled(now.Add(-11*time.Minute), now, true) {
		t.Fatal("draining gets a longer allowance")
	}
}

func TestQueueStallDecision(t *testing.T) {
	lastBeat := time.Unix(1_000, 0)
	observed := time.Unix(1_060, 0)
	slept := observed.Add(3 * time.Hour)
	if stalled, reset := queueStallDecision(lastBeat, observed, slept, time.Minute, false); stalled || !reset {
		t.Fatalf("sleep must rebase the poll baseline without exiting: stalled=%v reset=%v", stalled, reset)
	}
	wedged := observed.Add(11 * time.Minute)
	if stalled, reset := queueStallDecision(lastBeat, observed, wedged, 11*time.Minute, false); !stalled || reset {
		t.Fatalf("real stall must still exit: stalled=%v reset=%v", stalled, reset)
	}
}
