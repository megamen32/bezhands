package hub

import (
	"context"
	"net/http"
	"strings"
)

type offlineShellMCPKey struct{}
type offlineShellAuthorityKey struct{}
type offlineDurableBearerKey struct{}

type offlineShellAuthority struct {
	member nodeMember
}

func offlineShellMCP(r *http.Request) bool {
	return r != nil && r.Context().Value(offlineShellMCPKey{}) == true
}

// Credential classes have separate owner opt-ins. Managed digest verification
// does not use the JWT signer, even when the caller uses the same MCP route.
func (s *Server) offlineShellBearer(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) < 8 || !strings.EqualFold(auth[:7], "Bearer ") {
		return ""
	}
	token := strings.TrimSpace(auth[7:])
	if !validNodeAdmissionToken(token) {
		return ""
	}
	if strings.HasPrefix(token, "gptk_") {
		if s.cfg.OfflineDurableBearer {
			return token
		}
	} else if s.cfg.ReaderOfflineSharedSigner && s.cfg.OAuthClientSecret != "" && strings.Count(token, ".") == 2 {
		return token
	}
	return ""
}

func offlineShellProfileAllows(r *http.Request, target string) bool {
	profile, ok := AccessProfileFromRequest(r)
	if !ok || profile.ApprovalMode != approvalModeUnrestricted || !strings.HasPrefix(target, "shell:") ||
		target != "shell:"+canonicalShellQueueName(strings.TrimPrefix(target, "shell:")) {
		return false
	}
	if r.Context().Value(offlineDurableBearerKey{}) == true {
		return authorizeToolCall(r, target, "shell_exec") == nil
	}
	return containsString(profile.AllowedTargets, target) && containsString(profile.AllowedTools, "shell_exec")
}

func (s *Server) offlineShellTargetAllowed(r *http.Request, target string) bool {
	if !offlineShellProfileAllows(r, target) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.offlineShellExecutorAllowedLocked(r, target)
}

func (s *Server) offlineShellRPCAllowed(r *http.Request, body map[string]any) bool {
	params := mapValue(body["params"])
	switch firstString(body, "method") {
	case "initialize", "server/discover", "notifications/initialized", "tools/list", "tasks/get":
		return true
	case "tools/call":
		switch firstString(params, "name") {
		case "exec", "ro":
			return true
		case "job":
			_, scoped, err := decodeOwnerHandle(firstString(mapValue(params["arguments"]), "id", "job_id"))
			return err == nil && scoped
		case "search":
			target := firstString(mapValue(params["arguments"]), "target")
			return s.offlineShellTargetAllowed(r, target) || s.offlineRemoteAllowed(r, target)
		}
	}
	return false
}

func (s *Server) authenticateOfflineShellMCP(w http.ResponseWriter, r *http.Request) bool {
	return s.authenticateMemberOfflineShell(w, r)
}

// The isolated view verifies an applied snapshot without installing or
// modifying auth state. Both roles use the normal bearer verifier and binding.
func newOfflineShellAuthView(cfg Config, security securitySettings, bundle authSnapshot) *Server {
	view := &Server{cfg: cfg, security: security}
	view.cfg.ConfigDir, view.cfg.AuthMode, view.cfg.RelaxAuthChecks = "", "", false
	view.security.Bearer = maximumBearerSecurityProfile()
	view.installAuthMapsLocked(bundle)
	return view
}

func (s *Server) authenticateOfflineShellBearer(w http.ResponseWriter, r *http.Request, view *Server) (map[string]any, AccessProfile, bool) {
	token := s.offlineShellBearer(r)
	durable := strings.HasPrefix(token, "gptk_")
	claims, err := view.verifyJWTForRequest(r, token)
	if err != nil || (!durable && intFromAny(claims["exp"]) <= int(s.now().Unix())) {
		s.authAudit("mcp_auth_denied", r, map[string]any{"reason": "offline shell bearer verification failed"})
		if !s.authFailureRateLimited(w, r) {
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+s.oauthResourceMetadataURL(r)+`"`)
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "offline shell bearer not authorized"})
		}
		return nil, AccessProfile{}, false
	}
	var profile AccessProfile
	var bound bool
	if durable {
		profile, _, bound = view.accessProfileBinding(claims)
	} else {
		client, registered := view.oauthClients[oauthConnectionID(claims)]
		profile, bound = view.accessProfiles[client.ProfileID]
		bound = registered && bound
	}
	if !bound {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "offline shell requires an explicit shell_exec profile"})
		return nil, AccessProfile{}, false
	}
	claims["profile_id"] = profile.ID
	*r = *view.withLaunchConnection(r, claims)
	if durable {
		*r = *r.WithContext(context.WithValue(r.Context(), offlineDurableBearerKey{}, true))
	}
	return claims, profile, true
}

func (s *Server) offlineShellHasTarget(r *http.Request) bool {
	s.mu.Lock()
	for target := range s.localExecutors {
		if offlineShellProfileAllows(r, target) && s.offlineShellExecutorAllowedLocked(r, target) {
			s.mu.Unlock()
			return true
		}
	}
	staticTargets := make([]string, 0, len(s.nodePeers))
	for target := range s.nodePeers {
		staticTargets = append(staticTargets, target)
	}
	s.mu.Unlock()
	for _, target := range staticTargets {
		if s.offlineRemoteAllowed(r, target) {
			return true
		}
	}
	return false
}

// The caller holds s.mu. Historical reads still require the original task caller.
func (s *Server) offlineShellJobAllowedLocked(r *http.Request, job *shellJob) bool {
	target := "shell:" + job.Server
	pin := s.localShellIdentityLocked(target)
	return job.ToolName == "shell_exec" && offlineShellProfileAllows(r, target) && pin != nil &&
		(job.LocalExecutor == nil || *job.LocalExecutor == *pin)
}

// A reader's ordinary membership projection can lag the control database.
func (s *Server) offlineShellExecutorAllowedLocked(r *http.Request, target string) bool {
	_, offline := r.Context().Value(offlineShellAuthorityKey{}).(offlineShellAuthority)
	pin := s.localShellIdentityLocked(target)
	if pin == nil {
		return false
	}
	if offline {
		return s.memberOfflineShellExecutorAllowedLocked(r, target, pin)
	}
	return s.localShellEligibleLocked(target)
}
