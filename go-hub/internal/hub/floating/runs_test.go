package floating

import (
	"bytes"
	"context"
	"testing"
	"time"
)

func TestRunIsFetchedInParts(t *testing.T) {
	runs, want := NewRuns(time.Now), bytes.Repeat([]byte("0123456789"), 130_000)
	starts := make(chan struct{}, 2)
	work := func(context.Context) ([]byte, bool) { starts <- struct{}{}; return want, true }
	if !runs.Start(t.Context(), "id", "key", work) || !runs.Start(t.Context(), "id", "key", work) {
		t.Fatal("refused")
	}
	var got []byte
	for {
		p := runs.Wait(t.Context(), "id", len(got))
		if p.State != Done || p.Total != len(want) {
			t.Fatalf("%+v", p.State)
		}
		if got = append(got, p.Data...); len(got) == p.Total {
			break
		}
	}
	if !bytes.Equal(got, want) || len(starts) != 1 {
		t.Fatalf("bytes=%d starts=%d", len(got), len(starts))
	}
	if id, known := runs.ByKey("key"); !known || id != "id" {
		t.Fatal("key not found")
	}
}

// The leader lost the answer to "start" and asked on. If the run had not
// started by then, a late "start" must not begin it.
func TestRunAskedAboutBeforeItsStartNeverStarts(t *testing.T) {
	runs := NewRuns(time.Now)
	if runs.Wait(t.Context(), "late", 0).State != Absent || runs.Start(t.Context(), "late", "key", nil) {
		t.Fatal("late start ran")
	}
}

func TestRunGoesOnWhileNobodyWaits(t *testing.T) {
	runs, release := NewRuns(time.Now), make(chan struct{})
	runs.Start(t.Context(), "id", "", func(ctx context.Context) ([]byte, bool) {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return []byte("x"), true
	})
	short, stop := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer stop()
	if runs.Wait(short, "id", 0).State != Running {
		t.Fatal("not running")
	}
	runs.Cancel("id")
	if p := runs.Wait(t.Context(), "id", 0); p.State != Done || string(p.Data) != "x" {
		t.Fatalf("%+v", p)
	}
}

func TestFinishedRunsAreForgotten(t *testing.T) {
	now := start
	runs := NewRuns(func() time.Time { return now })
	runs.Start(t.Context(), "id", "key", func(context.Context) ([]byte, bool) { return nil, true })
	runs.Wait(t.Context(), "id", 0)
	now = now.Add(Retention)
	if _, known := runs.ByKey("key"); known {
		t.Fatal("remembered for ever")
	}
	runs.Start(t.Context(), "next", "", func(context.Context) ([]byte, bool) { return nil, true })
	runs.mu.Lock()
	defer runs.mu.Unlock()
	if runs.runs["id"] != nil {
		t.Fatal("not swept")
	}
}

func TestCallThatNeverLeftIsNoEarlierCall(t *testing.T) {
	runs := NewRuns(time.Now)
	runs.Start(t.Context(), "id", "key", func(context.Context) ([]byte, bool) { return nil, false })
	runs.Wait(t.Context(), "id", 0)
	if _, known := runs.ByKey("key"); known {
		t.Fatal("holds the key")
	}
}
