package server

import (
	"testing"
	"time"
)

func TestScreenDecision(t *testing.T) {
	now := time.Unix(100, 0)
	controller, visitor := screenKey{"c", "one"}, screenKey{"v", "two"}
	frame := screenFrameRef{id: "f", provider: "nova", width: 10, height: 20}
	state := screenState{
		sessions: map[screenKey]screenSession{controller: {frame: frame}, visitor: {frame: frame}},
		holder:   controller, leaseUntil: now.Add(screenLease),
	}
	for _, tc := range []struct {
		name, action, frame, provider string
		who                           screenKey
		person                        bool
		at                            time.Time
		x, y                          int
		wantController                string
		take, send, refuse            bool
	}{
		{name: "only holder clicks", action: "click", frame: "f", provider: "nova", who: controller, at: now, x: 9, y: 19, wantController: "you", send: true},
		{name: "other agent refused", action: "click", frame: "f", provider: "nova", who: visitor, at: now, wantController: "agent", refuse: true},
		{name: "explicit human takeover", action: "take", provider: "nova", who: visitor, person: true, at: now, wantController: "agent", take: true},
		{name: "agent cannot take from agent", action: "take", provider: "nova", who: visitor, at: now, wantController: "agent"},
		{name: "abandoned lease expires", action: "take", provider: "nova", who: visitor, at: now.Add(screenLease), wantController: "none", take: true},
		{name: "expiry refuses click", action: "click", frame: "f", provider: "nova", who: controller, at: now.Add(screenLease), wantController: "none", refuse: true},
		{name: "stale frame", action: "click", frame: "old", provider: "nova", who: controller, at: now, wantController: "you", refuse: true},
		{name: "different provider", action: "click", frame: "f", provider: "agent-desktop", who: controller, at: now, wantController: "you", refuse: true},
		{name: "outside frame", action: "click", frame: "f", provider: "nova", who: controller, at: now, x: 10, wantController: "you", refuse: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := decideScreen(state, tc.who, DesktopScreenRequest{Action: tc.action, Frame: tc.frame,
				Provider: tc.provider, Person: tc.person, X: tc.x, Y: tc.y}, tc.at)
			if d.controller != tc.wantController || d.acquire != tc.take || d.dispatch != tc.send || (d.refusal != "") != tc.refuse {
				t.Fatalf("unexpected decision %+v", d)
			}
		})
	}
}

func TestScreenExpiry(t *testing.T) {
	now := time.Unix(200, 0)
	old, active := screenKey{"agent", "old"}, screenKey{"person", "active"}
	state := screenState{sessions: map[screenKey]screenSession{
		old: {last: now.Add(-screenIdle)}, active: {last: now.Add(-time.Second)},
	}}
	expired, next := screenExpiry(state, now, false)
	if len(expired) != 1 || expired[0] != old || !next.Equal(now.Add(screenIdle-time.Second)) {
		t.Fatalf("expired %v, next %s", expired, next)
	}
}
