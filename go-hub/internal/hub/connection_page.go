package hub

import "net/http"

func (s *Server) connectionPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"detail": "method not allowed"})
		return
	}
	s.recordActivationTelemetry("connection_page_viewed")
	origin := s.origin(r)
	clientConfigs := map[string]any{}
	for _, clientID := range []string{"codex", "claude", "chatgpt", "custom"} {
		config := map[string]any{
			"transport":            "streamable_http",
			"url":                  origin + "/mcp",
			"authentication":       "oauth2_pkce",
			"authorization_server": origin + "/.well-known/oauth-authorization-server",
			"resource":             origin,
			"first_action":         map[string]any{"method": "tools/call", "tool": "discover", "arguments": map[string]any{}},
		}
		if clientID == "chatgpt" {
			config["actions_openapi"] = origin + "/actions/openapi.yaml"
		}
		clientConfigs[clientID] = config
	}
	payload := map[string]any{
		"hub_url":                    origin,
		"mcp_endpoint":               origin + "/mcp",
		"oauth_authorization_server": origin + "/.well-known/oauth-authorization-server",
		"oauth_protected_resource":   origin + "/.well-known/oauth-protected-resource",
		"actions_openapi":            origin + "/actions/openapi.yaml",
		"connection_principle":       "Use this Hub URL; the client-specific protocol details are derived here.",
		"client_configs":             clientConfigs,
		"clients": []map[string]any{
			{"id": "codex", "label": "Codex", "method": "OAuth Authorization Code + PKCE", "endpoint": origin + "/mcp"},
			{"id": "claude", "label": "Claude-compatible", "method": "OAuth Authorization Code + PKCE", "endpoint": origin + "/mcp"},
			{"id": "chatgpt", "label": "ChatGPT / Custom GPT", "method": "OAuth Authorization Code + PKCE", "endpoint": origin + "/mcp"},
			{"id": "custom", "label": "Custom MCP client", "method": "OAuth Authorization Code + PKCE", "endpoint": origin + "/mcp"},
		},
	}
	if r.URL.Path == "/connect.json" || r.Header.Get("Accept") == "application/json" {
		writeJSON(w, http.StatusOK, payload)
		return
	}

	lang := browserPageLanguage(w, r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
	_ = connectGuidePage[lang].Execute(w, connectGuideFor(origin))
}
