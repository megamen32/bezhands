package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestChildFailureIsolation(t *testing.T) {
	s, _, calls := directSchemaFixture(t, func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		json.NewDecoder(r.Body).Decode(&in)
		name := firstString(in, "target")
		if strings.HasSuffix(name, ":bad") {
			name = ""
		}
		writeJSON(w, 200, map[string]any{"status": "completed", "response": map[string]any{"tools": []any{map[string]any{"name": name}}}})
	})
	s.mu.Lock()
	p := s.agents["shell:peer"]
	for _, ref := range []string{"other", "bad"} {
		p.Meta["mcp_agents"] = append(p.Meta["mcp_agents"].([]any), map[string]any{"ref": ref, "enabled": true, "name": ref, "transport": "streamable-http"})
	}
	s.mu.Unlock()
	w := membershipHTTP(s, "POST", "/mcp-relay/tools", "schema-test-token", []byte(`{"target":"hub","children":true}`))
	var got struct {
		Response struct{ Servers, Failures []map[string]any }
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.Response.Servers) != 2 || len(got.Response.Failures) != 1 || !strings.Contains(w.Body.String(), "invalid_response") {
		t.Fatalf("%d %.240s", w.Code, w.Body.String())
	}
	if got.Response.Failures[0]["server_id"] != "mcp:shell:peer:bad" || !strings.Contains(w.Body.String(), childTargetFixture()) || !strings.Contains(w.Body.String(), "mcp:shell:peer:other") {
		t.Fatal(w.Body.String())
	}
	r := requestWithAccessProfile(httptest.NewRequest("POST", "/mcp-relay/tools", strings.NewReader(`{"target":"hub","children":true}`)), AccessProfile{ID: "limited", AccessMode: "full", AllowedTargets: []string{"hub", childTargetFixture()}, AllowedTools: []string{"schema", "list_tools"}})
	r.Header.Set("Authorization", "Bearer schema-test-token")
	w = httptest.NewRecorder()
	s.mcpRelayTools(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), childTargetFixture()) || strings.Contains(w.Body.String(), ":bad") || strings.Contains(w.Body.String(), ":other") || calls.Load() != 4 {
		t.Fatalf("scope: %d %s", w.Code, w.Body.String())
	}
}

func TestChildFailureReasons(t *testing.T) {
	for _, tc := range []struct {
		status int
		reason string
	}{{504, "machine_offline"}, {403, "access_denied"}, {503, "server_stopped"}, {410, "catalog_stale"}, {200, "invalid_response"}} {
		t.Run(tc.reason, func(t *testing.T) {
			s, _, _ := directSchemaFixture(t, func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, tc.status, map[string]any{"detail": "PRIVATE", "last_successful_refresh": "2026-01-01T00:00:00Z"})
			})
			w := membershipHTTP(s, "POST", "/mcp-relay/tools", "schema-test-token", []byte(`{"target":"mcp:shell:peer:sample","tool":"hello"}`))
			var got map[string]any
			json.Unmarshal(w.Body.Bytes(), &got)
			e := mapValue(got["error"])
			if w.Code != 200 || e["reason"] != tc.reason || mapValue(e["next_call"])["tool"] != "discover" || strings.Contains(w.Body.String(), "PRIVATE") || (tc.status == 410 && e["last_successful_refresh"] != "2026-01-01T00:00:00Z") {
				t.Fatalf("%d %.400s", w.Code, w.Body.String())
			}
		})
	}
}
