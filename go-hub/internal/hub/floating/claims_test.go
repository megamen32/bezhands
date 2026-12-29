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
	c := NewClaims(nil, true, start)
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
	c := NewClaims(nil, true, start)
	c.Ask(claim("k", "a"), start)
	c.Settle("k", "a", false, start)
	if c.Ask(claim("k", "b"), start).Vote != Free {
		t.Fatal("key still held")
	}
}

func TestVoterRemembersAcrossAnOrderlyStopOnly(t *testing.T) {
	c := NewClaims(nil, true, start)
	c.Ask(claim("k", "a"), start)
	kept, orderly := c.Close(start)
	if !orderly || c.Ask(claim("new", "a"), start).Vote != Unknown {
		t.Fatal("a stopped voter must promise nothing")
	}
	next := NewClaims(kept, orderly, start)
	if next.Ask(claim("k", "b"), start).Vote != Held || next.Ask(claim("other", "b"), start).Vote != Free {
		t.Fatal("orderly restart lost its memory")
	}
	crashed := NewClaims(nil, false, start)
	if crashed.Ask(claim("k", "b"), start).Vote != Unknown || crashed.Ask(claim("k", "c"), start).Vote != Held {
		t.Fatal("a crashed voter must say so and still record the claim")
	}
	// An orderly stop soon after a crash does not make it know again.
	if _, orderly := crashed.Close(start.Add(time.Minute)); orderly {
		t.Fatal("still blind")
	}
	if NewClaims(nil, false, start).Ask(claim("k", "b"), start.Add(Blind)).Vote != Free {
		t.Fatal("blind for ever")
	}
}

func TestDecide(t *testing.T) {
	free, unknown, held, other := Answer{Vote: Free}, Answer{Vote: Unknown}, Answer{Held, "args"}, Answer{Held, "different"}
	for name, c := range map[string]struct {
		voters  int
		own     Answer
		others  []Answer
		journal bool
		want    Verdict
	}{
		"majority": {3, free, []Answer{free}, false, Run},
		"two others suffice after the leader crashed": {3, unknown, []Answer{free, free}, false, Run},
		"a lost release does not block":               {3, free, []Answer{free, held}, false, Run},
		"no majority, nothing sent":                   {3, free, nil, false, Refused},
		"blind voters are not a majority":             {3, free, []Answer{unknown, unknown}, false, Refused},
		"asked before":                                {3, free, []Answer{held}, false, Repeated},
		"other arguments":                             {3, free, []Answer{other}, false, Conflict},
		"own journal knows it":                        {3, unknown, []Answer{free, free}, true, Repeated},
		"alone":                                       {1, free, nil, false, Run},
		"alone after a crash":                         {1, unknown, nil, false, Run},
		"alone, in the journal":                       {1, unknown, nil, true, Repeated},
		"of two, the other is away":                   {2, free, nil, false, Run},
		"of two, crashed and the other is away":       {2, unknown, nil, false, Refused},
		"of two, the other remembers":                 {2, unknown, []Answer{held}, false, Repeated},
	} {
		if got := Decide(c.voters, c.own, c.others, c.journal, "args"); got != c.want {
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
			nodes[i] = NewClaims(nil, true, start)
		}
		runs, now := 0, start
		for attempt := range 12 {
			now = now.Add(time.Duration(r.IntN(20)) * time.Second)
			leader, token := r.IntN(voters), strconv.Itoa(attempt)
			own, others := Answer{}, []Answer(nil)
			for i, node := range nodes {
				if i != leader && r.IntN(3) == 0 {
					continue // unreachable
				}
				answer := node.Ask(claim("k", token), now)
				if i == leader {
					own = answer
				} else if r.IntN(4) != 0 { // else the answer got lost
					others = append(others, answer)
				}
			}
			verdict := Decide(voters, own, others, false, "args")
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
				nodes[i] = NewClaims(nil, false, now)
			case 1:
				kept, orderly := nodes[i].Close(now)
				nodes[i] = NewClaims(kept, orderly, now)
			}
		}
		if runs > 1 {
			t.Fatalf("seed %d: ran %d times", seed, runs)
		}
	}
}
