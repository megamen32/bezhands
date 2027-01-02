package hub

import (
	"testing"
	"time"
)

func newTurns() *updateTurns { return &updateTurns{back: true} }

func TestOneHubAtATimeTakesTheTurn(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	a, b, c := newTurns(), newTurns(), newTurns()
	if err := a.begin(now); err != nil {
		t.Fatal(err)
	}
	if why := b.agree("b", "a", now) + c.agree("c", "a", now); why != "" || !a.grant() {
		t.Fatalf("the first one is refused: %q", why)
	}
	if b.begin(now) == nil {
		t.Fatal("a Hub that promised the turn takes it itself")
	}
	if c.agree("c", "b", now) == "" || a.agree("a", "b", now) == "" {
		t.Fatal("two Hubs got the turn")
	}
	if err := a.begin(now.Add(time.Minute)); err != nil {
		t.Fatalf("the second question right before the stop: %v", err)
	}
	// It is back: both are free again.
	b.done("a")
	c.done("b") // not from the one that has the promise
	if b.begin(now) != nil || c.agree("c", "b", now) == "" {
		t.Fatal("only the one that has the promise ends it")
	}
	// It never came back: the promise runs out.
	if why := c.agree("c", "b", now.Add(updateTurnTerm())); why != "" {
		t.Fatal(why)
	}
	if fresh := new(updateTurns); fresh.agree("c", "a", now) == "" {
		t.Fatal("a Hub that has just started and follows nobody yet agreed")
	}
}

func TestOfTwoThatAskAtOnceOneGoesOn(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	for _, aFirst := range []bool{true, false} {
		a, b := newTurns(), newTurns()
		_, _ = a.begin(now), b.begin(now)
		var toA, toB string
		if aFirst {
			toA, toB = b.agree("b", "a", now), a.agree("a", "b", now)
		} else {
			toB, toA = a.agree("a", "b", now), b.agree("b", "a", now)
		}
		if toA != "" || !a.grant() || toB == "" || b.grant() {
			t.Fatalf("a first=%v: a refused by %q, b refused by %q", aFirst, toA, toB)
		}
	}
}

func TestWhoHasToAgree(t *testing.T) {
	group := orderedElectorate{ids: []string{"a", "b", "c"}}
	old, target := updateRelease{Build: 1280, Commit: "x"}, updateRelease{Build: 1281, Commit: "y"}
	yes := func(running updateRelease, absent ...string) updateTurnAnswer {
		return updateTurnAnswer{Yes: true, Running: running, Absent: absent}
	}
	for name, tc := range map[string]struct {
		leads   bool
		answers map[string]updateTurnAnswer
		gone    []string
		want    string
	}{
		"both agree":                   {false, map[string]updateTurnAnswer{"b": yes(old), "c": yes(old)}, nil, ""},
		"one refuses":                  {false, map[string]updateTurnAnswer{"b": yes(old), "c": {Why: "занят"}}, nil, "c: занят"},
		"one is silent":                {false, map[string]updateTurnAnswer{"b": yes(old)}, nil, "c не отвечает"},
		"one is off for long":          {false, map[string]updateTurnAnswer{"b": yes(old, "c")}, []string{"c"}, ""},
		"only this Hub misses it":      {false, map[string]updateTurnAnswer{"b": yes(old)}, []string{"c"}, "c не отвечает"},
		"it came back and refuses":     {false, map[string]updateTurnAnswer{"b": yes(old, "c"), "c": {Why: "занят"}}, []string{"c"}, "c: занят"},
		"both are off for long":        {false, nil, []string{"b", "c"}, "без этого сервера не останется большинства"},
		"the coordinator is too early": {true, map[string]updateTurnAnswer{"b": yes(target), "c": yes(old)}, nil, "ведущий обновляется последним, ждёт c"},
		"the coordinator is the last":  {true, map[string]updateTurnAnswer{"b": yes(target), "c": yes(updateRelease{Build: 1282})}, nil, ""},
		"one is behind for long":       {true, map[string]updateTurnAnswer{"b": yes(target, "c"), "c": {Why: "не догнал", Behind: true}}, []string{"c"}, ""},
		"one is behind since today":    {false, map[string]updateTurnAnswer{"b": yes(old), "c": {Why: "не догнал", Behind: true}}, nil, "c: не догнал"},
		"two are behind for long":      {false, map[string]updateTurnAnswer{"b": {Behind: true}, "c": {Behind: true}}, []string{"b", "c"}, "без этого сервера не останется большинства"},
		// REMOVE_AFTER(1280)
		"both run 1279":                {true, map[string]updateTurnAnswer{"b": {Former: true}, "c": {Former: true}}, nil, ""},
		"one runs 1279, one refuses":   {false, map[string]updateTurnAnswer{"b": {Former: true}, "c": {Why: "занят"}}, nil, "c: занят"},
		"one runs 1279, one is silent": {false, map[string]updateTurnAnswer{"b": {Former: true}}, nil, "c не отвечает"},
		"the coordinator with one off": {true, map[string]updateTurnAnswer{"b": yes(target, "c")}, []string{"c"}, ""},
	} {
		if got := updateTurnRefusal("a", group, tc.leads, target, tc.answers, tc.gone, func(id string) string { return id }); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestTheCoordinatorWaitsADayForOneThatCannotUpdate(t *testing.T) {
	now, day := time.Unix(1_800_000_000, 0), 24*time.Hour
	target, next := updateRelease{Build: 1280, Commit: "y"}, updateRelease{Build: 1281, Commit: "z"}
	began := updateWait{target, now}
	for name, tc := range map[string]struct {
		from    updateWait
		target  updateRelease
		at      time.Time
		want    updateWait
		waiting bool
	}{
		"the first question":           {updateWait{}, target, now, began, true},
		"a minute before the day":      {began, target, now.Add(day - time.Minute), began, true},
		"after a day":                  {began, target, now.Add(day), began, false},
		"the next release starts anew": {began, next, now.Add(day), updateWait{next, now.Add(day)}, true},
	} {
		if got, waiting := tc.from.next(tc.target, day, tc.at); got != tc.want || waiting != tc.waiting {
			t.Errorf("%s: %v %v, want %v %v", name, got, waiting, tc.want, tc.waiting)
		}
	}
}

func TestAbsenceIsCountedWithoutGaps(t *testing.T) {
	now, day, ids := time.Unix(1_800_000_000, 0), 24*time.Hour, []string{"a", "b", "c"}
	turns := newTurns()
	// c is there all the time, but never catches up with the others.
	behind := map[string]updateTurnAnswer{"b": {}, "c": {Behind: true}}
	for minutes := range 24 * 60 {
		at := now.Add(time.Duration(minutes) * time.Minute)
		turns.saw("a", ids, behind, at)
		if gone := turns.absent(ids, day, at); len(gone) != 0 {
			t.Fatalf("too soon, after %d minutes: %v", minutes, gone)
		}
	}
	turns.saw("a", ids, behind, now.Add(day))
	if gone := turns.absent(ids, day, now.Add(day)); len(gone) != 1 || gone[0] != "c" {
		t.Fatalf("after a day: %v", gone)
	}
	turns.saw("a", ids, map[string]updateTurnAnswer{"b": {}, "c": {}}, now.Add(day+time.Minute))
	turns.saw("a", ids, map[string]updateTurnAnswer{"b": {}}, now.Add(day+time.Hour))
	if gone := turns.absent(ids, day, now.Add(day+time.Hour)); len(gone) != 0 {
		t.Fatalf("it had caught up an hour ago: %v", gone)
	}
}

func TestAHubIsBackWhenItsInstallerIsThrough(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	turns := &updateTurns{started: now}
	if turns.arrive(now.Add(time.Minute)) || turns.agree("b", "a", now) == "" {
		t.Fatal("the installer may still go back to the former version")
	}
	if turns.finish() {
		t.Fatal("the others would be told before this Hub has caught up")
	}
	if !turns.arrive(now.Add(time.Minute)) || turns.agree("b", "a", now) != "" {
		t.Fatal("both conditions hold, it is back")
	}
	if turns.arrive(now.Add(2 * time.Minute)) {
		t.Fatal("the others are told once")
	}
	if !turns.finish() {
		t.Fatal("a Hub that was never stopped is told at once")
	}
	// Its next installer gave up before this Hub was back.
	early := &updateTurns{started: now}
	if early.begin(now) != nil || !early.grant() || early.finish() || !early.arrive(now.Add(time.Second)) {
		t.Fatal("the others are held for a turn that nobody uses")
	}
	// Nobody speaks for a Hub that was only restarted, or whose installer died.
	silent := &updateTurns{started: now}
	if silent.arrive(now.Add(updateTurnTerm())) || !silent.isBack() {
		t.Fatal("it is back when the promise of the others has run out, and has nothing to end")
	}
}

func TestAHubLooksAtTheOthersOftenOnlyUntilItIsBack(t *testing.T) {
	o := &orderedControl{turns: updateTurns{started: time.Now()}}
	if next := o.nextUpdateLook(); next != updateTurnLook {
		t.Fatalf("the others wait for it, it looks again after %s", next)
	}
	o.turns.back = true
	if next := o.nextUpdateLook(); next != 5*time.Minute {
		t.Fatalf("nobody waits for it, it looks again after %s", next)
	}
}
