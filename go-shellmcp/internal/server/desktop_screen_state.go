package server

import (
	"sync"
	"time"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/calljournal"
)

// The screen protocol keeps only coordinates and a single-use token, never pixels.
// Limits bound unauthenticated input IDs, retained metadata and concurrent images.
const (
	screenIdle             = time.Minute
	screenLease            = 30 * time.Second
	screenOperationTimeout = 8 * time.Second
	screenSessions         = 32
	screenMaxData          = 8 * 1024 * 1024 // Cloud OS wire limit, in base64 bytes
)

type DesktopScreenRequest struct {
	Provider, Instance, Session, Principal, Action, Frame               string
	Scope, Actor, ActorName, CallerClient, CallerSession, CallerAccount string
	Person                                                              bool
	X, Y                                                                int
	AdmitClick                                                          func(xy string) bool
}

type desktopScreenSummary struct {
	Scope          string
	Caller         calljournal.Caller
	Started, Ended time.Time
	Frames         uint64
}

type screenKey struct{ principal, session string }

type screenDisplay struct {
	ID                  string
	X, Y, Width, Height float64
}

type screenFrameRef struct {
	id, provider, generation string
	display                  screenDisplay
	width, height            int
}

type screenSession struct {
	summary desktopScreenSummary
	person  bool
	last    time.Time
	frame   screenFrameRef
}

type screenState struct {
	sessions   map[screenKey]screenSession
	holder     screenKey
	leaseUntil time.Time
}

type desktopScreen struct {
	// All input through either registered desktop provider holds op until delivery
	// finishes. A takeover cannot race an already dispatched operation.
	op            sync.Mutex
	mu            sync.Mutex
	state         screenState
	agentActive   bool
	timer         *time.Timer
	timerRevision uint64
	journal       func(desktopScreenSummary)
}

func (s screenState) controller(key screenKey, now time.Time) string {
	if s.holder == (screenKey{}) || !now.Before(s.leaseUntil) {
		return "none"
	}
	if s.holder == key {
		return "you"
	}
	if s.sessions[s.holder].person {
		return "person"
	}
	return "agent"
}

type screenDecision struct {
	controller, refusal               string
	observe, acquire, close, dispatch bool
}

func decideScreen(state screenState, key screenKey, req DesktopScreenRequest, now time.Time) screenDecision {
	controller := state.controller(key, now)
	session, exists := state.sessions[key]
	d := screenDecision{controller: controller}
	switch req.Action {
	case "release":
		d.close = exists
		if controller == "you" {
			d.controller = "none"
		}
	case "frame":
		if !exists && len(state.sessions) >= screenSessions {
			d.refusal = "Too many active screen sessions; close one or wait for it to expire."
		} else {
			d.observe = true
		}
	case "take":
		if controller != "none" && controller != "you" && !(req.Person && controller == "agent") {
			return d
		}
		if session.frame.id == "" || session.frame.provider != req.Provider {
			d.refusal = "Read a fresh frame before taking the mouse."
		} else {
			d.acquire = true
		}
	case "click":
		switch {
		case controller != "you":
			d.refusal = "You do not control the mouse; see controller and take the mouse first."
		case session.frame.id == "" || session.frame.id != req.Frame || session.frame.provider != req.Provider:
			d.refusal = "Frame is stale, not yours, or already used; read a fresh frame. Do not retry an unconfirmed click."
		case req.X < 0 || req.Y < 0 || req.X >= session.frame.width || req.Y >= session.frame.height:
			d.refusal = "Click is outside the frame."
		default:
			d.dispatch = true
		}
	}
	return d
}

func screenExpiry(s screenState, now time.Time, all bool) ([]screenKey, time.Time) {
	var expired []screenKey
	var next time.Time
	for key, sess := range s.sessions {
		deadline := sess.last.Add(screenIdle)
		if all || !now.Before(deadline) {
			expired = append(expired, key)
		} else if next.IsZero() || deadline.Before(next) {
			next = deadline
		}
	}
	return expired, next
}

func (d *desktopScreen) finishLocked(key screenKey, now time.Time) {
	sess, ok := d.state.sessions[key]
	if d.state.holder == key {
		d.state.holder = screenKey{}
		d.state.leaseUntil = time.Time{}
	}
	delete(d.state.sessions, key)
	if ok && d.journal != nil {
		sess.summary.Ended = now
		d.journal(sess.summary)
	}
}

func (d *desktopScreen) expireLocked(now time.Time, all bool) {
	expired, next := screenExpiry(d.state, now, all)
	for _, key := range expired {
		d.finishLocked(key, now)
	}
	if d.timer != nil {
		d.timer.Stop()
		d.timer = nil
	}
	d.timerRevision++
	if !next.IsZero() {
		revision := d.timerRevision
		d.timer = time.AfterFunc(next.Sub(now), func() {
			d.op.Lock()
			defer d.op.Unlock()
			d.mu.Lock()
			defer d.mu.Unlock()
			if revision == d.timerRevision {
				d.expireLocked(time.Now(), false)
			}
		})
	}
}

func (d *desktopScreen) close() {
	d.op.Lock()
	defer d.op.Unlock()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.expireLocked(time.Now(), true)
}
