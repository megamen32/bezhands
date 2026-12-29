// Package floating holds the rules for MCP servers that belong to no machine:
// who may run a call, what is known about a call that was already asked for,
// and how the record of such a server is kept.
package floating

import (
	"sync"
	"time"
)

const (
	// CallLimit bounds one call, so a claim whose end nobody reported can expire.
	CallLimit = 30 * time.Minute
	// Retention is how long a finished call is remembered.
	Retention = 15 * time.Minute
	// Blind is how long a voter that lost its claims says so. A claim it has
	// forgotten may belong to a call that still runs.
	Blind = CallLimit + Retention
	// clockSlack is how far two clocks may differ and still be believed.
	clockSlack = 30 * time.Second
	maxClaims  = 50_000
)

// Claim asks for the right to run the call with this key once. Token tells
// apart two attempts for one key, also two of the same leader.
type Claim struct {
	Key         string `json:"key"`
	Fingerprint string `json:"fingerprint"`
	Token       string `json:"token"`
	Birth
}

// Birth is what is known about the age of a key. The zero value: nothing.
type Birth struct {
	New    bool      `json:"-"`               // made by the asking Hub for this very attempt
	Mine   bool      `json:"-"`               // made by the asking Hub for an earlier attempt
	Issued time.Time `json:"issued,omitzero"` // the time the key itself carries
}

type Vote string

const (
	Free    Vote = "free"    // recorded for the asker
	Held    Vote = "held"    // another attempt has it
	Unknown Vote = "unknown" // recorded, but an earlier claim may be forgotten
	// No vote at all: the voter is stopping or full, and recorded nothing.
)

type Answer struct {
	Vote        Vote   `json:"vote"`
	Fingerprint string `json:"fingerprint,omitempty"` // of the claim that holds the key
}

type Entry struct {
	Claim
	Expires time.Time `json:"expires"`
}

// Claims is the memory of one voter. A key goes to the first asker only.
type Claims struct {
	mu      sync.Mutex
	entries map[string]Entry
	since   time.Time // nothing asked after it is forgotten
	unsaved bool      // the next start would not know that this one ran
	closed  bool
}

// NewClaims starts a voter that remembers kept, and everything asked after
// since. After a crash since is now: what was promised before may be forgotten,
// and the voter says so until every such promise has expired.
func NewClaims(kept []Entry, since, now time.Time) *Claims {
	c := &Claims{entries: make(map[string]Entry, len(kept)), since: since}
	for _, e := range kept {
		if now.Before(e.Expires) {
			c.entries[e.Key] = e
		}
	}
	return c
}

// Unsaved tells whether the mark of this run failed to reach the disk. Until it
// does, the voter vouches for nothing.
func (c *Claims) Unsaved(yes bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.unsaved = yes
}

func (c *Claims) Ask(claim Claim, now time.Time) Answer {
	c.mu.Lock()
	defer c.mu.Unlock()
	held, known := c.entries[claim.Key]
	if known && now.Before(held.Expires) && held.Token != claim.Token {
		return Answer{Vote: Held, Fingerprint: held.Fingerprint}
	}
	if c.closed || !known && !c.roomLocked(now) {
		return Answer{}
	}
	c.entries[claim.Key] = Entry{Claim: claim, Expires: now.Add(Blind)}
	if !c.unsaved && c.remembersLocked(claim.Birth, now) {
		return Answer{Vote: Free}
	}
	return Answer{Vote: Unknown}
}

// remembersLocked tells whether an earlier claim for a key of this age would
// still be here. Elapsed time counts, not the clock at the start: it may have
// been wrong after a power cut. A key from the future proves nothing either.
func (c *Claims) remembersLocked(b Birth, now time.Time) bool {
	known, age := now.Sub(c.since), now.Sub(b.Issued)
	return c.since.IsZero() || known >= Blind || !b.Issued.IsZero() && age >= -clockSlack && age < known-clockSlack
}

func (c *Claims) roomLocked(now time.Time) bool {
	if len(c.entries) < maxClaims {
		return true
	}
	for key, e := range c.entries {
		if !now.Before(e.Expires) {
			delete(c.entries, key)
		}
	}
	return len(c.entries) < maxClaims
}

// Settle ends an attempt. A call that never left gives the key back; any other
// is remembered from its end, not from its start.
func (c *Claims) Settle(key, token string, left bool, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, known := c.entries[key]
	switch {
	case !known || e.Token != token:
	case left:
		e.Expires = now.Add(Retention)
		c.entries[key] = e
	default:
		delete(c.entries, key)
	}
}

// Kept lists what must not be forgotten, for NewClaims.
func (c *Claims) Kept(now time.Time) (kept []Entry, since time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, e := range c.entries {
		if now.Before(e.Expires) {
			kept = append(kept, e)
		}
	}
	return kept, c.since
}

// Close stops promising.
func (c *Claims) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
}

type Verdict string

const (
	Run       Verdict = "run"       // this attempt alone may send the call
	Repeated  Verdict = "repeated"  // the call was asked for before
	Conflict  Verdict = "conflict"  // the key belongs to other arguments
	Forgotten Verdict = "forgotten" // it may have been asked for before a crash
	Refused   Verdict = "refused"   // not enough voters answered
)

// Decide counts the votes. Two majorities share a voter, and that voter gave
// the key to one attempt only, so two attempts can never both run: not even
// when the former leader is still alive. own is the vote of the asking Hub.
func Decide(voters int, own Answer, others []Answer, fingerprint string) Verdict {
	free, unknown, held := count(own, others)
	// Fewer than three Hubs have no majority to lose. Then the leader goes by
	// what it holds itself, and it writes its claims down before it sends.
	allowed := free > voters/2
	if voters < 3 {
		complete := free+unknown == voters
		allowed = held.Vote == "" && (own.Vote == Free || own.Vote == Unknown && complete)
	}
	if allowed {
		return Run
	}
	return denied(held, unknown > 0 && free+unknown > voters/2, fingerprint)
}

// DecideMine is Decide for a key that the asking Hub made for an earlier
// attempt. No other Hub began a call with it, so its own memory decides; the
// others only help to find a call that it has forgotten.
func DecideMine(own Answer, others []Answer, fingerprint string) Verdict {
	if own.Vote == Free {
		return Run
	}
	_, _, held := count(own, others)
	return denied(held, own.Vote == Unknown, fingerprint)
}

func count(own Answer, others []Answer) (free, unknown int, held Answer) {
	for _, a := range append([]Answer{own}, others...) {
		switch a.Vote {
		case Free:
			free++
		case Unknown:
			unknown++
		case Held:
			held = a
		}
	}
	return free, unknown, held
}

func denied(held Answer, forgotten bool, fingerprint string) Verdict {
	switch {
	case held.Vote == Held && held.Fingerprint != fingerprint:
		return Conflict
	case held.Vote == Held:
		return Repeated
	case forgotten:
		return Forgotten
	}
	return Refused
}
