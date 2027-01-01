package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	shell "github.com/megamen32/gptadmin/go-shellmcp/runtime"
)

const desktopScreenTool = "desktop_screen"

type desktopScreenExecutor interface {
	DesktopScreen(context.Context, shell.DesktopScreenRequest) map[string]any
}

func (s *Server) SetLocalDesktopScreenExecutor(executor desktopScreenExecutor) {
	s.screenExecutor = executor
}

var screenOpaqueID = regexp.MustCompile("^[a-zA-Z0-9._~-]{1,160}$")

func desktopScreenDefinition() map[string]any {
	id := func() map[string]any { return map[string]any{"type": "string", "pattern": screenOpaqueID.String()} }
	point := func() map[string]any { return map[string]any{"type": "integer", "minimum": 0, "maximum": 16383} }
	return map[string]any{
		"name":        desktopScreenTool,
		"description": "View a machine's live screen via its selected computer_use provider. Use the shell: machine ID from discover and a unique window session ID. Frame shows who controls the mouse. Take before clicking; click once with the latest frame ID and image pixel coordinates. Release when done. Frames are not saved.",
		"inputSchema": map[string]any{"type": "object", "required": []string{"machine", "session", "action"}, "additionalProperties": false,
			"properties": map[string]any{"machine": map[string]any{"type": "string"}, "session": id(), "frame": id(), "x": point(), "y": point(),
				"action":      map[string]any{"type": "string", "enum": []string{"frame", "take", "release", "click"}},
				"approval_id": map[string]any{"type": "string", "description": "Existing approval, when the computer_use policy requires it."}}},
	}
}

func screenPointArg(value any) (int, bool) {
	n, ok := value.(float64)
	if !ok || n < 0 || n >= 16384 || math.Trunc(n) != n {
		return 0, false
	}
	return int(n), true
}

func parseScreenArgs(args map[string]any) (string, shell.DesktopScreenRequest, error) {
	machine := firstString(args, "machine")
	name, ok := strings.CutPrefix(machine, "shell:")
	req := shell.DesktopScreenRequest{Session: firstString(args, "session"), Action: firstString(args, "action")}
	if !ok || !screenOpaqueID.MatchString(name) || !screenOpaqueID.MatchString(req.Session) {
		return "", req, fmt.Errorf("machine must be a shell: ID from discover; session must be an opaque window ID")
	}
	switch req.Action {
	case "frame", "take", "release":
	case "click":
		var x, y bool
		req.Frame = firstString(args, "frame")
		req.X, x = screenPointArg(args["x"])
		req.Y, y = screenPointArg(args["y"])
		if !x || !y || !screenOpaqueID.MatchString(req.Frame) {
			return "", req, fmt.Errorf("click requires the frame ID and integer pixel coordinates x and y")
		}
	default:
		return "", req, fmt.Errorf("action must be frame, take, release or click")
	}
	return machine, req, nil
}

func screenExpectedRefusal(controller, problem string) map[string]any {
	return map[string]any{"controller": controller, "problem": problem}
}

func screenMCPResult(out map[string]any) map[string]any {
	text := firstString(out, "error", "message", "problem")
	if text == "" {
		text = "Screen controller: " + firstString(out, "controller")
	}
	result := map[string]any{"resultType": "complete", "structuredContent": out,
		"content": []map[string]any{{"type": "text", "text": text}}}
	if out["error"] != nil || out["isError"] == true {
		result["isError"] = true
	}
	return result
}

func (s *Server) screenAdminCookie(r *http.Request) *http.Cookie {
	cookies := r.CookiesNamed(adminSessionCookieName)
	if len(cookies) == 1 && r.Header.Get("Origin") == s.origin(r) && s.authenticatedAdminCookie(r) {
		return cookies[0]
	}
	return nil
}

func (s *Server) screenPrincipal(r *http.Request) string {
	if principal := connectionPrincipal(r); principal != "" {
		return principal
	}
	if s.cfg.CtlToken != "" && tokenMatches(r, s.cfg.CtlToken) {
		return connectionDigest("desktop-screen", r.Header.Get("Authorization"))
	}
	if cookie := s.screenAdminCookie(r); cookie != nil {
		return connectionDigest("desktop-screen-admin-cookie", cookie.Value)
	}
	return ""
}

// Human priority is bound to an existing trusted browser authentication path,
// not a client name, role, request flag or the window's session string.
func (s *Server) screenPerson(r *http.Request) bool {
	if s.screenAdminCookie(r) != nil {
		return true
	}
	claims, _ := r.Context().Value(authClaimsContextKey{}).(map[string]any)
	if firstString(claims, "oauth_binding_id") == "" || firstString(claims, "jti") != "" {
		return false
	}
	s.mu.Lock()
	client := s.oauthClients[oauthConnectionID(claims)]
	s.mu.Unlock()
	if client.Revoked || client.FirstGrant || len(client.RedirectURIs) != 1 {
		return false
	}
	redirect := client.RedirectURIs[0]
	if !slices.Contains(s.cfg.OAuthAllowedRedirects, redirect) {
		return false
	}
	u, err := url.Parse(redirect)
	return err == nil && u.Scheme == "https" && validExplicitOAuthRedirect(redirect)
}

func (s *Server) screenRoute(machine string) (bool, Agent, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	local := s.localShellIdentityLocked(machine) != nil
	parent, ok := s.exposedAgentByIDLocked(machine)
	if !ok || parent.Status != "online" || !truthyAny(parent.Meta["approved"]) {
		return local, Agent{}, "offline"
	}
	settings := mapValue(s.settings.Values["preferred_slots"])
	const slot = "computer_use"
	ref := effectiveSlot(slot, firstString(mapValue(settings["defaults"]), slot), firstString(mapValue(settings[machine]), slot),
		localSlotChoice(firstString(parent.Meta, "slot_choices"), slot))
	child, ok := s.exposedAgentByIDLocked("mcp:" + machine + ":" + ref)
	if !ok || !isChildMCPAgent(child) || child.Transport != "stdio" {
		return local, Agent{}, "slot_unavailable"
	}
	return local, child, ""
}

func screenPermissionError(message string) map[string]any {
	return map[string]any{"code": -32003, "message": message, "data": map[string]any{"executed": false}}
}

// The authenticated panel/CLI bridge must not put a screen call into the
// generic job path. Preserve the same request and error envelope as /mcp.
func (s *Server) adminDesktopScreen(w http.ResponseWriter, r *http.Request, args map[string]any, instructionContext string) {
	params := map[string]any{"name": desktopScreenTool, "arguments": args}
	if instructionContext != "" {
		params["_meta"] = map[string]any{instructionContextMeta: instructionContext}
	}
	body := map[string]any{"jsonrpc": "2.0", "id": "admin-screen", "method": "tools/call", "params": params}
	original, err := json.Marshal(body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"detail": "invalid desktop screen arguments"})
		return
	}
	r = requestWithInstructionContext(r, params)
	if s.screenAdminCookie(r) != nil {
		r = nonAgentWorkflow(r)
	}
	releaseAuthAdmission(r)
	s.callDesktopScreen(w, r, body, original)
}

func (s *Server) callDesktopScreen(w http.ResponseWriter, r *http.Request, body map[string]any, original []byte) {
	w.Header().Set("Cache-Control", "no-store")
	params := mapValue(body["params"])
	args := mapValue(params["arguments"])
	machine, req, err := parseScreenArgs(args)
	id := body["id"]
	respond := func(out, rpcError map[string]any) {
		envelope := map[string]any{"jsonrpc": "2.0", "id": id}
		if rpcError != nil {
			envelope["error"] = rpcError
		} else {
			if req.Action == "click" && out["problem"] != nil {
				out["isError"] = true
			}
			result := screenMCPResult(out)
			if isMCP20260728Request(r, body) {
				envelope["result"] = withMCPServerResultMeta(result, "gptadmin-go-hub", BuildVersion)
			} else {
				envelope["result"] = result
			}
		}
		writeJSON(w, http.StatusOK, envelope)
	}
	if err != nil {
		respond(nil, map[string]any{"code": -32602, "message": err.Error()})
		return
	}
	if !profileAllowsTarget(r, machine) || requestAccessMode(r) == accessModeReadonly {
		respond(nil, screenPermissionError("access profile denies computer_use for this machine"))
		return
	}
	req.Principal = s.screenPrincipal(r)
	if req.Principal == "" {
		respond(nil, screenPermissionError("desktop_screen requires a verified connection or admin session"))
		return
	}
	// Count live wire images, including ones relayed by this Hub, against a
	// process-wide concurrency ceiling before any allocation or remote call.
	select {
	case s.screenAdmission <- struct{}{}:
		defer func() { <-s.screenAdmission }()
	default:
		respond(map[string]any{"controller": "none", "error": "Screen service is busy; try another frame.", "executed": false}, nil)
		return
	}
	local, child, problem := s.screenRoute(machine)
	if !local {
		if s.forwardNodePeerRequest(w, r, machine, original, "/mcp") {
			return
		}
		if problem == "" {
			problem = "slot_unavailable"
		}
		respond(screenExpectedRefusal("none", problem), nil)
		return
	}
	if problem != "" || s.screenExecutor == nil {
		if problem == "" {
			problem = "slot_unavailable"
		}
		respond(screenExpectedRefusal("none", problem), nil)
		return
	}
	if !agentOwnerConnectionAllowed(r, child) {
		respond(nil, screenPermissionError("computer_use provider requires its authorized connection"))
		return
	}
	target := child.AgentID
	req.Provider = firstString(child.Meta, "child_ref")
	req.Instance = firstString(child.Meta, "connection_instance")
	req.Person = s.screenPerson(r)
	caller := taskCallerFromRequest(r)
	origin := executionOriginForCaller(caller)
	req.Scope, req.Actor, req.ActorName = historyScope(caller), origin.ConnectionID, origin.ConnectionName
	req.CallerClient, req.CallerSession, req.CallerAccount = origin.CallerClient, origin.CallerSession, origin.CallerAccount
	if req.Actor == "" {
		req.Actor = s.actorForRequest(r)
	}
	approval := firstString(args, "approval_id")
	admit := func(tool string, toolArgs map[string]any, execute bool) map[string]any {
		if err := authorizeToolAction(r, target, tool, toolArgs); err != nil {
			return screenPermissionError(err.Error())
		}
		if failure := s.requireInstructionContext(r, target, tool); failure != nil {
			return map[string]any{"code": -32004, "message": "Read the current connection instructions before using computer_use.", "data": failure}
		}
		if !execute {
			return nil
		}
		if failure, blocked := s.approvalGate(r, target, tool, toolArgs, approval); blocked {
			return map[string]any{"code": -32004, "message": "computer_use approval required", "data": failure}
		}
		if failure, blocked := s.boundedAutonomousGate(r, target, tool, toolArgs); blocked {
			return map[string]any{"code": -32005, "message": "computer_use budget exhausted", "data": failure}
		}
		return nil
	}
	tool := "desktop_screenshot"
	var toolArgs map[string]any = map[string]any{"screen": 0}
	if req.Action != "frame" {
		tool, toolArgs = "desktop_mouse_click", nil
	}
	if denial := admit(tool, toolArgs, req.Action == "frame"); denial != nil {
		respond(nil, denial)
		return
	}
	if req.Action != "release" {
		for _, probe := range []string{"desktop_status", "desktop_list_displays"} {
			if denial := admit(probe, nil, false); denial != nil {
				respond(nil, denial)
				return
			}
		}
	}
	release, admitted := s.beginNodeSubmission(machine, desktopScreenTool)
	if !admitted {
		respond(screenExpectedRefusal("none", "offline"), nil)
		return
	}
	defer release()
	var clickDenial map[string]any
	req.AdmitClick = func(xy string) bool {
		_, current, unavailable := s.screenRoute(machine)
		if unavailable != "" || current.AgentID != target || firstString(current.Meta, "connection_instance") != req.Instance {
			clickDenial = screenPermissionError("computer_use provider changed; read a fresh frame")
		} else {
			clickDenial = admit("desktop_mouse_click", map[string]any{"xy": xy}, true)
		}
		return clickDenial == nil
	}
	respond(s.screenExecutor.DesktopScreen(r.Context(), req), clickDenial)
}
