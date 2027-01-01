package node

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

type fakeUpdates struct {
	fullUpdates
	busy, off, died          bool
	check                    updateCheck
	started, retired         int
	startErr, lastErr, state error
}

func newFakeUpdates() *fakeUpdates {
	f := &fakeUpdates{}
	f.job = updateJob{
		enabled: func() bool { return !f.off },
		running: func(context.Context) (bool, bool, error) { return f.busy, f.died, f.state },
		start:   func(context.Context) error { f.started++; return f.startErr },
		last:    func() (updateCheck, error) { return f.check, f.lastErr },
		retire:  func(context.Context) error { f.retired++; return nil },
	}
	return f
}

func TestTheNodeItselfStartsItsUpdates(t *testing.T) {
	ctx, begin := context.Background(), time.Unix(1_800_000_000, 0)
	at := func(minutes int) time.Time { return begin.Add(time.Duration(minutes) * time.Minute) }
	f := newFakeUpdates()
	// The former system timer has just checked. The node still makes its own first check.
	f.check = updateCheck{At: begin.Unix() - 5}
	f.step(ctx, begin)
	if f.started != 1 || f.retired != 0 {
		t.Fatalf("first look: started=%d retired=%d", f.started, f.retired)
	}
	f.busy = true
	f.step(ctx, at(1))
	f.busy, f.check = false, updateCheck{At: at(1).Unix() + 20}
	f.step(ctx, at(2))
	if f.started != 1 || f.retired != 1 {
		t.Fatalf("after a good check: started=%d retired=%d", f.started, f.retired)
	}
	if state, problem, checked := f.Report(); state != "checked" || problem != "" || checked != f.check.At {
		t.Fatalf("report %q %q %d", state, problem, checked)
	}
	// Another node of the machine asked at 09: the next own check is due at 19.
	f.step(ctx, at(9))
	f.check.At = at(9).Unix()
	f.step(ctx, at(12))
	if f.started != 1 {
		t.Fatal("a second check followed too soon")
	}
	f.step(ctx, at(19))
	if f.started != 2 || f.retired != 1 {
		t.Fatalf("regular check: started=%d retired=%d", f.started, f.retired)
	}
}

func TestAFailedCheckIsVisibleAndKeepsTheFormerSchedule(t *testing.T) {
	ctx, begin := context.Background(), time.Unix(1_800_000_000, 0)
	for name, tc := range map[string]struct {
		after func(*fakeUpdates)
		want  string
	}{
		"the job says why":   {func(f *fakeUpdates) { f.check = updateCheck{At: begin.Unix() + 30, Problem: "HTTP 503"} }, "HTTP 503"},
		"the job broke off":  {func(f *fakeUpdates) { f.died = true }, "запущенная проверка выпуска оборвалась, причина в журнале службы"},
		"unreadable result":  {func(f *fakeUpdates) { f.lastErr = errors.New("bad json") }, "итог проверки не читается: bad json"},
		"no answer about it": {func(f *fakeUpdates) { f.state = errors.New("timeout") }, "не видно, идёт ли обновление: timeout"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeUpdates()
			f.step(ctx, begin)
			tc.after(f)
			f.step(ctx, begin.Add(time.Minute))
			state, problem, checked := f.Report()
			if state != "failed" || problem != tc.want || checked < begin.Unix() || f.retired != 0 {
				t.Fatalf("report %q %q %d, retired=%d", state, problem, checked, f.retired)
			}
		})
	}
	f := newFakeUpdates()
	f.startErr = errors.New("no such unit")
	f.step(ctx, begin)
	if _, problem, _ := f.Report(); problem != "обновление не запустилось: no such unit" {
		t.Fatalf("problem %q", problem)
	}
	f.step(ctx, begin.Add(fullUpdateInterval))
	if f.started != 2 {
		t.Fatal("a refused start was not tried again")
	}
}

// The leader refuses the whole heartbeat of a member over one bad text.
func TestTheReasonFitsAHeartbeat(t *testing.T) {
	f := newFakeUpdates()
	f.set(updateCheck{At: 1, Problem: "строка\nещё\x00 " + strings.Repeat("ы", 300)})
	_, problem, _ := f.Report()
	if len(problem) > 240 || strings.ContainsAny(problem, "\r\n") || !utf8.ValidString(problem) {
		t.Fatalf("%d bytes: %q", len(problem), problem)
	}
}

func TestAnUpdateSwitchedOffStartsNothing(t *testing.T) {
	f := newFakeUpdates()
	f.off = true
	f.step(context.Background(), time.Unix(1_800_000_000, 0))
	if state, _, _ := f.Report(); f.started != 0 || state != "" {
		t.Fatalf("started=%d state=%q", f.started, state)
	}
}
