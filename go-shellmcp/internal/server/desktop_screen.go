package server

import (
	"context"
	"crypto/rand"
	"errors"
	"time"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/calljournal"
)

func (s *Server) recordScreenSession(summary desktopScreenSummary) {
	args := map[string]any{"started": summary.Started.UTC(), "ended": summary.Ended.UTC(), "frames": summary.Frames}
	s.calls.Complete(calljournal.Call{ID: "screen_" + rand.Text(), At: summary.Started.UnixMilli(),
		Scope: summary.Scope, Caller: summary.Caller, Tool: "desktop_screen", Args: calljournal.EncodeArgs(args)},
		calljournal.Outcome{At: summary.Ended.UnixMilli(), MS: summary.Ended.Sub(summary.Started).Milliseconds()})
}

func screenReply(controller, problem, refusal string) map[string]any {
	reply := map[string]any{"controller": controller}
	if problem != "" {
		reply["problem"] = problem
	}
	if refusal != "" {
		reply["error"] = refusal
		reply["executed"] = false
	}
	return reply
}

// DesktopScreen is not an executor job or an MCP child tool entrypoint. Its
// caller is the embedded authenticated Hub; only this response owns the pixels.
func (s *Server) DesktopScreen(ctx context.Context, req DesktopScreenRequest) map[string]any {
	d := &s.screen
	key := screenKey{req.Principal, req.Session}
	if !d.op.TryLock() {
		d.mu.Lock()
		controller := d.state.controller(key, time.Now())
		if controller == "none" && d.agentActive {
			controller = "agent"
		}
		d.mu.Unlock()
		return screenReply(controller, "", "The desktop is busy; wait for its current operation to finish.")
	}
	defer d.op.Unlock()
	now := time.Now()
	d.mu.Lock()
	d.expireLocked(now, false)
	decision := decideScreen(d.state, key, req, now)
	session := d.state.sessions[key]
	if decision.close {
		d.finishLocked(key, now)
		d.expireLocked(now, false)
	}
	d.mu.Unlock()
	controller := decision.controller
	if !(decision.observe || decision.acquire || decision.dispatch) {
		return screenReply(controller, "", decision.refusal)
	}
	backend, ok := s.screenBackend(req.Provider)
	if !ok || (req.Instance != "" && req.Instance != s.mcpConnectionInstanceAt(req.Provider, backend.epoch)) {
		return screenReply(controller, "slot_unavailable", "")
	}
	ctx, cancel := context.WithTimeout(ctx, screenOperationTimeout)
	defer cancel()
	status := backend.call(ctx, screenStatusTool, nil)
	problem := screenStatusProblem(status, !decision.observe)
	if problem != "" {
		if decision.dispatch {
			return screenReply(controller, problem, "The click was refused before dispatch.")
		}
		return screenReply(controller, problem, "")
	}
	now = time.Now()
	if decision.acquire || decision.dispatch {
		if session.frame.generation != backend.instance {
			return screenReply(controller, "", "The desktop provider changed; read a fresh frame.")
		}
		d.mu.Lock()
		current := decideScreen(d.state, key, req, now)
		switch {
		case decision.acquire && current.acquire:
			if d.state.holder != key {
				previous := d.state.sessions[d.state.holder]
				if previous.frame.id != "" {
					previous.frame = screenFrameRef{}
					d.state.sessions[d.state.holder] = previous
				}
			}
			d.state.holder = key
			d.state.leaseUntil = now.Add(screenLease)
			session.last = now
			session.person = req.Person
			d.state.sessions[key] = session
			d.expireLocked(now, false)
		}
		d.mu.Unlock()
		if decision.acquire && current.acquire {
			return screenReply("you", "", "")
		}
		if !current.dispatch {
			return screenReply(current.controller, "", current.refusal)
		}
		display, ok := screenFirstDisplay(backend.call(ctx, screenDisplaysTool, nil))
		if !ok || display != session.frame.display {
			return screenReply(controller, "", "The display changed; read a fresh frame.")
		}
		// Check the lease again immediately before dispatch, after the display probe.
		d.mu.Lock()
		controller = d.state.controller(key, time.Now())
		d.mu.Unlock()
		if controller != "you" {
			return screenReply(controller, "", "The mouse lease expired before dispatch.")
		}
		xy := screenXY(session.frame, req.X, req.Y)
		if req.AdmitClick == nil || !req.AdmitClick(xy) {
			return screenReply(controller, "", "The click was refused before dispatch.")
		}
		// Once authorized, this frame identifies at most one attempted click,
		// even if the child disconnects after receiving it.
		d.mu.Lock()
		now = time.Now()
		controller = d.state.controller(key, now)
		if controller == "you" {
			state := d.state.sessions[key]
			state.frame = screenFrameRef{}
			d.state.sessions[key] = state
		}
		d.mu.Unlock()
		if controller != "you" {
			return screenReply(controller, "", "The mouse lease expired before dispatch.")
		}
		result := backend.call(ctx, screenClickTool, map[string]any{"xy": xy})
		if !screenClickDelivered(result) {
			problem := screenProblem(result, true)
			if screenClickNotDelivered(result) {
				return screenReply(controller, problem, "The provider refused input before sending the click.")
			}
			reply := screenReply(controller, problem, "Click not confirmed. Inspect a fresh frame; do not retry this click.")
			delete(reply, "executed")
			reply["isError"] = true
			return reply
		}
		now = time.Now()
		d.mu.Lock()
		// Successful input renews control, but viewing never renews it.
		d.state.leaseUntil = now.Add(screenLease)
		session.frame = screenFrameRef{}
		session.last = now
		d.state.sessions[key] = session
		d.expireLocked(now, false)
		d.mu.Unlock()
		return screenReply("you", "", "")
	}

	displays := backend.call(ctx, screenDisplaysTool, nil)
	display, ok := screenFirstDisplay(displays)
	if !ok {
		return screenReply(controller, screenProblem(displays, false), "")
	}
	raw := backend.call(ctx, screenCaptureTool, map[string]any{"screen": 0})
	frame, width, height := screenImage(raw)
	if frame == nil {
		return screenReply(controller, screenProblem(raw, false), "")
	}
	check, ok := screenFirstDisplay(backend.call(ctx, screenDisplaysTool, nil))
	if !ok || check != display {
		return screenReply(controller, "slot_unavailable", "")
	}
	id := rand.Text()
	frame["id"] = id
	now = time.Now()
	d.mu.Lock()
	if d.state.sessions == nil {
		d.state.sessions = make(map[screenKey]screenSession)
	}
	session = d.state.sessions[key] // Expiry may have run while capturing.
	if session.summary.Started.IsZero() {
		session.summary = desktopScreenSummary{
			Scope: req.Scope, Started: now,
			Caller: calljournal.Caller{Connection: req.Actor, ConnectionName: req.ActorName,
				Client: req.CallerClient, Session: req.CallerSession, Account: req.CallerAccount},
		}
	}
	session.summary.Frames++
	session.last = now
	session.frame = screenFrameRef{id, req.Provider, backend.instance, display, width, height}
	d.state.sessions[key] = session
	controller = d.state.controller(key, now)
	d.expireLocked(now, false)
	d.mu.Unlock()
	return map[string]any{"controller": controller, "frame": frame}
}

func screenProviderRead(tool string) bool {
	switch tool {
	case screenStatusTool, screenDisplaysTool:
		return true
	}
	return false
}

// The default is conservative: compound tools, continuations and new tools
// can send input. Don't infer safety from a name such as "snapshot" or "get".
func (s *Server) guardDesktopChild(ref, tool string) (func(), error) {
	if !desktopProvider(ref) || screenProviderRead(tool) {
		return func() {}, nil
	}
	d := &s.screen
	if !d.op.TryLock() {
		return nil, errors.New("desktop is busy: another screen or agent operation is in progress")
	}
	d.mu.Lock()
	controller := d.state.controller(screenKey{}, time.Now())
	if controller != "none" {
		d.mu.Unlock()
		d.op.Unlock()
		return nil, errors.New("desktop mouse is controlled by a " + controller + " in a screen session; wait for release")
	}
	// Old frames must not drive coordinates after an out-of-band action.
	for key, sess := range d.state.sessions {
		sess.frame = screenFrameRef{}
		d.state.sessions[key] = sess
	}
	d.agentActive = true
	d.mu.Unlock()
	return func() {
		d.mu.Lock()
		d.agentActive = false
		d.mu.Unlock()
		d.op.Unlock()
	}, nil
}
