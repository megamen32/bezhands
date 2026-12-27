package hub

import (
	"net/http"
	"strings"
)

// auditSecurityEvents is how many security events the journal page looks through.
const auditSecurityEvents = 5000

// securityEvent tells the events that answer "who signed in and who looked at
// secrets". They are rare, so they get their own file: in the common one,
// ordinary requests push them out of reach within hours.
func securityEvent(name string) bool {
	switch name {
	case "vault_pending": // every use of a secret by a command
		return false
	case "decoy_secret_used", "oauth_authorize_ok", "oauth_authorize_denied", "oauth_token_issued",
		"hub_settings_changed", "hub_settings_rollback", "agent_cleanup_policy_changed":
		return true
	}
	for _, prefix := range []string{"admin_login_", "vault_", "security_", "mfa_", "webauthn_", "bootstrap_"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

func onlySecurityEvents(events []auditEvent) []auditEvent {
	out := []auditEvent{}
	for _, event := range events {
		if securityEvent(event.Name) {
			out = append(out, event)
		}
	}
	return out
}

// securityAuditPath puts the file beside the common one.
func securityAuditPath(common string) string {
	if common == "" {
		return ""
	}
	return strings.TrimSuffix(common, ".jsonl") + "-security.jsonl"
}

// securityAuditSnapshot adds what the common window still holds, so records
// older than the separate file and failed appends are not lost from view.
func (s *Server) securityAuditSnapshot() ([]auditEvent, error) {
	own, err := readAuditTail(securityAuditPath(s.auditStatePath()), auditSecurityEvents)
	if err != nil {
		return nil, err
	}
	recent, err := s.auditSnapshot(auditSecurityEvents)
	if err != nil {
		return nil, err
	}
	return mergeAudit(own, onlySecurityEvents(recent), auditSecurityEvents), nil
}

// firstInHour reports the first call of a session in an hour and forgets
// earlier hours.
func firstInHour(seen map[string]int64, session string, hour int64) bool {
	for key, at := range seen {
		if at != hour {
			delete(seen, key)
		}
	}
	if _, ok := seen[session]; ok {
		return false
	}
	seen[session] = hour
	return true
}

// auditVaultList records that somebody opened the list of secrets.
func (s *Server) auditVaultList(r *http.Request) {
	session := ""
	if cookie, err := r.Cookie(adminSessionCookieName); err == nil {
		session = sha256Hex([]byte(cookie.Value))
	}
	s.mu.Lock()
	if s.vaultListSeen == nil {
		s.vaultListSeen = map[string]int64{}
	}
	first := firstInHour(s.vaultListSeen, session, s.now().Unix()/3600)
	s.mu.Unlock()
	if first {
		s.authAudit("vault_list", r, map[string]any{"actor": "owner"})
	}
}

// revealEvent describes one opened secret without its name or reference. The
// page writes no decoy alarm: the owner opens decoys here too.
func revealEvent(ref, owner string) map[string]any {
	event := map[string]any{"vault_id": sha256Hex([]byte(ref))}
	if owner == decoyVault {
		event["decoy"] = true
	}
	return event
}
