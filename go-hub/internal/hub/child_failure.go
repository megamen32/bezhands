package hub

import (
	"net/http"
	"time"
)

func (s *Server) childSchemaList(r *http.Request) map[string]any {
	s.mu.Lock()
	visible := s.publicAgentsLocked(r)
	s.mu.Unlock()
	servers, failures := []map[string]any{}, []map[string]any{}
	for _, child := range visible {
		if !isChildMCPAgent(child) {
			continue
		}
		req := s.personalChildRequest(r, child)
		if !catalogChildAllowed(req, child) || s.authorizePublicFacade(req, "schema", map[string]any{"target": child.AgentID}) != nil {
			continue
		}
		result := s.directChildSchemaForRequest(req, child)
		if result["status"] == "completed" {
			servers = append(servers, result)
		} else {
			failures = append(failures, result)
		}
	}
	return map[string]any{"server_id": "hub", "status": "completed", "response": map[string]any{"servers": servers, "failures": failures, "complete": len(failures) == 0}}
}

func childFailureReason(child Agent, code string, status int) string {
	health := mapValue(child.Meta["health"])
	switch code {
	case "access_denied", "owner_denied", "child_authorization_required", "permission_denied":
		return "access_denied"
	case "invalid_tools", "malformed_response", "invalid_response":
		return "invalid_response"
	case "connector_changed", "catalog_stale", "metadata_unavailable":
		return "catalog_stale"
	case "machine_offline", "server_stopped", "executable_not_found":
		return code
	}
	switch {
	case mapValue(health["protocol"])["state"] == "auth_required":
		return "access_denied"
	case child.Status == "offline":
		return "machine_offline"
	case mapValue(health["process"])["state"] == "exited":
		return "server_stopped"
	case status == 410 || child.Status == "stale":
		return "catalog_stale"
	case code == "timeout" || code == "transport_unavailable":
		return "machine_offline"
	case code == "owner_status_unavailable" && status == 200:
		return "invalid_response"
	case status == 503 || code == "connection_closed" || code == "reader_unavailable":
		return "server_stopped"
	}
	return "unavailable"
}

func childFailure(child Agent, reason, message string) map[string]any {
	query := child.AgentID
	switch reason {
	case "access_denied":
		query = ""
	case "executable_not_found":
		message = "The configured executable was not found on the online client. Fix the executable before retrying."
	}
	return map[string]any{"code": "child_schema_unavailable", "reason": reason, "message": message, "next_call": map[string]any{"tool": "discover", "arguments": map[string]any{"query": query}}}
}

func (s *Server) childLastRefresh(r *http.Request, child Agent, reported string) any {
	fingerprint := childSearchFingerprint(s, child)
	c := s.childSearchCache()
	key := childSearchCacheKey(r, child)
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.entries[key]; e != nil && e.fingerprint == fingerprint && !e.loadedAt.IsZero() {
		return e.loadedAt.UTC().Format(time.RFC3339Nano)
	}
	if ts, err := time.Parse(time.RFC3339Nano, reported); err == nil {
		return ts.UTC().Format(time.RFC3339Nano)
	}
	return nil
}
