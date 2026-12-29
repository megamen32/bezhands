package floating

import (
	"math/rand/v2"
	"strconv"
	"testing"
	"time"
)

var start = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

func claim(key, token string) Claim { return Claim{Key: key, Fingerprint: "args", Token: token} }

func TestKeyGoesToTheFirstAskerUntilTheCallIsForgotten(t *testing.T) {
	c := NewClaims(nil, time.Time{}, start)
	if c.Ask(claim("k", "a"), start).Vote != Free || c.Ask(claim("k", "a"), start).Vote != Free {
		t.Fatal("the first asker, also when its question arrives twice")
	}
	if got := c.Ask(claim("k", "b"), start); got != (Answer{Held, "args"}) {
		t.Fatalf("second asker: %+v", got)
	}
	// Remembered from the end of a long call, not from its start.
	end := start.Add(CallLimit)
	c.Settle("k", "b", true, end) // not its claim
	c.Settle("k", "a", true, end)
	if c.Ask(claim("k", "b"), end.Add(Retention-time.Second)).Vote != Held || c.Ask(claim("k", "b"), end.Add(Retention)).Vote != Free {
		t.Fatal("retention does not run from the end of the call")
	}
}

func TestCallThatNeverLeftGivesTheKeyBack(t *testing.T) {
	c := NewClaims(nil, time.Time{}, start)
	c.Ask(claim("k", "a"), start)
	c.Settle("k", "a", false, start)
	if c.Ask(claim("k", "b"), start).Vote != Free {
		t.Fatal("key still held")
	}
}

func TestVoterRemembersAcrossAnOrderlyStopOnly(t *testing.T) {
	c := NewClaims(nil, time.Time{}, start)
	c.Ask(claim("k", "a"), start)
	c.Close()
	if c.Ask(claim("new", "a"), start).Vote != "" {
		t.Fatal("a stopped voter must promise nothing")
	}
	kept, since := c.Kept(start)
	next := NewClaims(kept, since, start)
	if next.Ask(claim("k", "b"), start).Vote != Held || next.Ask(claim("other", "b"), start).Vote != Free {
		t.Fatal("orderly restart lost its memory")
	}
	crashed := NewClaims(nil, start, start)
	if crashed.Ask(claim("k", "b"), start).Vote != Unknown || crashed.Ask(claim("k", "c"), start).Vote != Held {
		t.Fatal("a crashed voter must say so and still record the claim")
	}
	// A Hub without a majority writes its claims down as it goes.
	if NewClaims(kept, start, start).Ask(claim("k", "b"), start).Vote != Held {
		t.Fatal("a written claim is forgotten")
	}
	// An orderly stop soon after a crash neither ends the blind time nor starts it anew.
	kept, since = crashed.Kept(start.Add(40 * time.Minute))
	again := NewClaims(kept, since, start.Add(40*time.Minute))
	if again.Ask(claim("x", "b"), start.Add(Blind-time.Second)).Vote != Unknown || again.Ask(claim("y", "b"), start.Add(Blind)).Vote != Free {
		t.Fatal("blind time does not run from the crash")
	}
}

// A crash must not stop calls that cannot have been asked for before it.
func TestCrashedVoterVouchesForKeysIssuedAfterTheCrash(t *testing.T) {
	now := start.Add(2 * time.Minute)
	for name, c := range map[string]struct {
		issued time.Time
		want   Vote
	}{
		"after the crash":            {now, Free},
		"before the crash":           {start.Add(-time.Second), Unknown},
		"as the voter began":         {start.Add(clockSlack), Unknown},
		"by a clock that is fast":    {now.Add(2 * clockSlack), Unknown},
		"at a time that nobody told": {time.Time{}, Unknown},
	} {
		v, asked := NewClaims(nil, start, start), claim("k", "a")
		asked.Issued = c.issued
		if got := v.Ask(asked, now).Vote; got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
		if v.Ask(claim("k", "b"), now).Vote != Held {
			t.Errorf("%s: not recorded", name)
		}
	}
	// Without its mark on disk the next start would believe that it knows.
	v, asked := NewClaims(nil, time.Time{}, start), claim("k", "a")
	asked.Issued = now
	v.Unsaved(true)
	if v.Ask(asked, now).Vote != Unknown {
		t.Error("promised without a mark on disk")
	}
	v.Unsaved(false)
	if v.Ask(claim("other", "a"), now).Vote != Free {
		t.Error("the mark is there now")
	}
}

func TestDecideMine(t *testing.T) {
	free, unknown, held := Answer{Vote: Free}, Answer{Vote: Unknown}, Answer{Held, "args"}
	for name, c := range map[string]struct {
		own    Answer
		others []Answer
		want   Verdict
	}{
		"it never left":                         {free, []Answer{held}, Run},
		"it left":                               {held, nil, Repeated},
		"forgotten here, others never heard":    {unknown, []Answer{free, free}, Forgotten},
		"forgotten here, another one remembers": {unknown, []Answer{free, held}, Repeated},
		"stopping":                              {Answer{}, []Answer{free, free}, Refused},
	} {
		if got := DecideMine(c.own, c.others, "args"); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

func TestDecide(t *testing.T) {
	free, unknown, held, other := Answer{Vote: Free}, Answer{Vote: Unknown}, Answer{Held, "args"}, Answer{Held, "different"}
	for name, c := range map[string]struct {
		voters int
		own    Answer
		others []Answer
		want   Verdict
	}{
		"majority": {3, free, []Answer{free}, Run},
		"two others suffice after the leader crashed": {3, unknown, []Answer{free, free}, Run},
		"a lost release does not block":               {3, free, []Answer{free, held}, Run},
		"no majority, nothing sent":                   {3, free, nil, Refused},
		"blind voters are not a majority":             {3, free, []Answer{unknown, unknown}, Forgotten},
		"all crashed, the key is not new":             {3, unknown, []Answer{unknown, unknown}, Forgotten},
		"one blind, one away":                         {3, free, []Answer{unknown}, Forgotten},
		"a stopping voter gives no vote":              {3, free, []Answer{{}, {}}, Refused},
		"of two, both stopping":                       {2, unknown, []Answer{{}}, Refused},
		"alone and stopping":                          {1, Answer{}, nil, Refused},
		"asked before":                                {3, free, []Answer{held}, Repeated},
		"other arguments":                             {3, free, []Answer{other}, Conflict},
		"alone":                                       {1, free, nil, Run},
		"alone, asked before a crash":                 {1, held, nil, Repeated},
		"alone after a crash":                         {1, unknown, nil, Run},
		"of two, the other is away":                   {2, free, nil, Run},
		"of two, crashed and the other is away":       {2, unknown, nil, Refused},
		"of two, the other remembers":                 {2, unknown, []Answer{held}, Repeated},
	} {
		if got := Decide(c.voters, c.own, c.others, "args"); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

// Whatever is lost, crashes or restarts, and whoever thinks it leads, one key
// is never run twice while it is remembered.
func TestNoKeyRunsTwice(t *testing.T) {
	for seed := range uint64(3000) {
		r := rand.New(rand.NewPCG(seed, 7))
		voters := 3 + 2*r.IntN(2)
		nodes := make([]*Claims, voters)
		for i := range nodes {
			nodes[i] = NewClaims(nil, time.Time{}, start)
		}
		runs, now := 0, start
		issued := start.Add(time.Duration(r.IntN(20)) * time.Second)
		for attempt := range 12 {
			now = now.Add(time.Duration(r.IntN(20)) * time.Second)
			if attempt == 0 {
				now = issued
			}
			leader, token := r.IntN(voters), strconv.Itoa(attempt)
			own, others := Answer{}, []Answer(nil)
			for i, node := range nodes {
				if i != leader && r.IntN(3) == 0 {
					continue // unreachable
				}
				asked := claim("k", token)
				if seed%2 == 0 { // half of the keys carry their time
					asked.Issued = issued
				}
				answer := node.Ask(asked, now)
				if i == leader {
					own = answer
				} else if r.IntN(4) != 0 { // else the answer got lost
					others = append(others, answer)
				}
			}
			verdict := Decide(voters, own, others, "args")
			if verdict == Run {
				runs++
			}
			for _, node := range nodes {
				if r.IntN(3) != 0 {
					node.Settle("k", token, verdict == Run, now)
				}
			}
			switch i := r.IntN(voters); r.IntN(4) {
			case 0:
				nodes[i] = NewClaims(nil, now, now)
			case 1:
				nodes[i].Close()
				kept, since := nodes[i].Kept(now)
				nodes[i] = NewClaims(kept, since, now)
			}
		}
		if runs > 1 {
			t.Fatalf("seed %d: ran %d times", seed, runs)
		}
	}
}

// The same for a key that a Hub made itself. Its first attempt asks nobody.
func TestNoOwnKeyRunsTwice(t *testing.T) {
	for seed := range uint64(3000) {
		r := rand.New(rand.NewPCG(seed, 9))
		own, others := NewClaims(nil, time.Time{}, start), []*Claims{NewClaims(nil, time.Time{}, start), NewClaims(nil, time.Time{}, start)}
		runs, now := 0, start
		for attempt := range 8 {
			token := strconv.Itoa(attempt)
			mine, answers := own.Ask(claim("k", token), now), []Answer(nil)
			for _, other := range others {
				if r.IntN(2) == 0 {
					answers = append(answers, other.Ask(claim("k", token), now))
				}
			}
			run := attempt == 0 || DecideMine(mine, answers, "args") == Run
			if run {
				runs++
			}
			own.Settle("k", token, run, now)
			for _, other := range others {
				if r.IntN(2) == 0 {
					other.Settle("k", token, run, now)
				}
			}
			now = now.Add(time.Duration(r.IntN(60)) * time.Second)
			if r.IntN(3) == 0 {
				own = NewClaims(nil, now, now)
			}
			if r.IntN(3) == 0 {
				others[r.IntN(2)] = NewClaims(nil, now, now)
			}
		}
		if runs != 1 {
			t.Fatalf("seed %d: ran %d times", seed, runs)
		}
	}
}
