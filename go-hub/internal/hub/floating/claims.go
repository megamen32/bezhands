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
	Blind     = CallLimit + Retention
	maxClaims = 50_000
)

// Claim asks for the right to run the call with this key once. Token tells
// apart two attempts for one key, also two of the same leader.
type Claim struct {
	Key         string `json:"key"`
	Fingerprint string `json:"fingerprint"`
	Token       string `json:"token"`
}

type Vote string

const (
	Free    Vote = "free"    // recorded for the asker
	Held    Vote = "held"    // another attempt has it
	Unknown Vote = "unknown" // recorded, but an earlier claim may be forgotten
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
	blind   time.Time
	closed  bool
}

// NewClaims starts a voter. Without the claims of an orderly stop it cannot
// know what it promised, and says so until every such promise has expired.
func NewClaims(kept []Entry, orderly bool, now time.Time) *Claims {
	c := &Claims{entries: make(map[string]Entry, len(kept))}
	for _, e := range kept {
		if now.Before(e.Expires) {
			c.entries[e.Key] = e
		}
	}
	if !orderly {
		c.blind = now.Add(Blind)
	}
	return c
}

func (c *Claims) Ask(claim Claim, now time.Time) Answer {
	c.mu.Lock()
	defer c.mu.Unlock()
	held, known := c.entries[claim.Key]
	if known && now.Before(held.Expires) && held.Token != claim.Token {
		return Answer{Vote: Held, Fingerprint: held.Fingerprint}
	}
	if c.closed || !known && !c.roomLocked(now) {
		return Answer{Vote: Unknown}
	}
	c.entries[claim.Key] = Entry{Claim: claim, Expires: now.Add(Blind)}
	if now.Before(c.blind) {
		return Answer{Vote: Unknown}
	}
	return Answer{Vote: Free}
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

// Kept lists what must not be forgotten.
func (c *Claims) Kept(now time.Time) []Entry {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.keptLocked(now)
}

func (c *Claims) keptLocked(now time.Time) (kept []Entry) {
	for _, e := range c.entries {
		if now.Before(e.Expires) {
			kept = append(kept, e)
		}
	}
	return kept
}

// Close stops promising and returns the promises for the next start.
func (c *Claims) Close(now time.Time) (kept []Entry, orderly bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	return c.keptLocked(now), !now.Before(c.blind)
}

type Verdict string

const (
	Run      Verdict = "run"      // this attempt alone may send the call
	Repeated Verdict = "repeated" // the call was asked for before
	Conflict Verdict = "conflict" // the key belongs to other arguments
	Refused  Verdict = "refused"  // not enough voters answered; nothing was sent
)

// Decide counts the votes. Two majorities share a voter, and that voter gave
// the key to one attempt only, so two attempts can never both run: not even
// when the former leader is still alive. own is the vote of the asking Hub.
func Decide(voters int, own Answer, others []Answer, fingerprint string) Verdict {
	free, held := 0, Answer{}
	for _, a := range append([]Answer{own}, others...) {
		switch a.Vote {
		case Free:
			free++
		case Held:
			held = a
		}
	}
	// Fewer than three Hubs have no majority to lose. Then the leader goes by
	// what it holds itself, and it writes its claims down before it sends.
	allowed := free > voters/2
	if voters < 3 {
		complete := len(others) == voters-1
		allowed = held.Vote == "" && (own.Vote == Free || own.Vote == Unknown && complete)
	}
	switch {
	case allowed:
		return Run
	case held.Vote == Held && held.Fingerprint != fingerprint:
		return Conflict
	case held.Vote == Held:
		return Repeated
	}
	return Refused
}
