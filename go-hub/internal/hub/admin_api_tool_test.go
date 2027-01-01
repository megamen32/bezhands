package hub

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func adminAPIServer(t *testing.T) *Server {
	t.Helper()
	return New(Config{CtlToken: "ctl", ConfigDir: t.TempDir(), PublicOrigin: "https://hub.example"})
}

func TestAdminAPIToolLetsFullAccessReachThePanelRoutes(t *testing.T) {
	s := adminAPIServer(t)
	defer s.Close()
	got, status := accessToolTest(t, s, "ctl", "admin_api", map[string]any{"method": "GET", "path": "/admin/api/settings"})
	if status != 200 || got["status"] != float64(200) || len(mapValue(got["body"])) == 0 {
		t.Fatalf("read: %d %v", status, got)
	}
	got, status = accessToolTest(t, s, "ctl", "admin_api", map[string]any{"method": "PUT", "path": "/admin/api/machine-display", "body": map[string]any{"action": "not-a-action"}})
	if status != 400 || got["status"] != float64(400) {
		t.Fatalf("the route's own validation must answer the write: %d %v", status, got)
	}
	got, status = accessToolTest(t, s, "ctl", "admin_api", map[string]any{"method": "GET", "path": "/admin/api/no-such-route"})
	if status != 404 || got["status"] != float64(404) {
		t.Fatalf("unknown route: %d %v", status, got)
	}
	for _, args := range []map[string]any{
		{"method": "GET", "path": "/mcp"},
		{"method": "HEAD", "path": "/admin/api/settings"},
		{"method": "GET", "path": "/admin/api/settings?limit=1"},
		{"method": "POST", "path": "/admin/api/settings", "body": "text"},
	} {
		if _, status := accessToolTest(t, s, "ctl", "admin_api", args); status != 400 {
			t.Fatalf("%v: %d", args, status)
		}
	}
	if got, status := s.callAdminAPITool(nil, map[string]any{"method": "GET", "path": "/admin/api/settings"}); status != 401 {
		t.Fatalf("unauthenticated dispatch: %d %v", status, got)
	}
}

func TestAdminAPIToolKeepsRestrictedConnectionsRestricted(t *testing.T) {
	s := adminAPIServer(t)
	defer s.Close()
	ordinary, record, err := s.issueManagedMCPToken("ordinary", 7, "https://hub.example", "https://hub.example")
	if err != nil {
		t.Fatal(err)
	}
	if _, status := accessToolTest(t, s, ordinary, "admin_api", map[string]any{"method": "GET", "path": "/admin/api/settings"}); status != 403 {
		t.Fatalf("ordinary connection read the admin API: %d", status)
	}
	if _, status := accessToolTest(t, s, "ctl", "access_profiles", map[string]any{"action": "create", "id": "reader", "profile": map[string]any{"access_mode": "readonly", "allowed_targets": []string{"hub"}, "allowed_tools": []string{"status"}}}); status != 200 {
		t.Fatalf("profile: %d", status)
	}
	reader, status := accessToolTest(t, s, "ctl", "access_clients", map[string]any{"action": "issue", "client_id": "named-reader", "profile_id": "reader", "access_mode": "readonly", "ttl_days": 7})
	if status != 200 {
		t.Fatalf("issue: %d", status)
	}
	readerToken := firstString(reader, "access_token")
	if _, status := accessToolTest(t, s, readerToken, "admin_api", map[string]any{"method": "GET", "path": "/admin/api/settings"}); status != 403 {
		t.Fatalf("read-only connection used admin_api: %d", status)
	}
	if _, status := accessToolTest(t, s, "ctl", "access_clients", map[string]any{"action": "revoke", "id": record.ID}); status != 200 {
		t.Fatalf("revoke: %d", status)
	}
	if _, status := accessToolTest(t, s, ordinary, "admin_api", map[string]any{"method": "GET", "path": "/admin/api/settings"}); status == 200 {
		t.Fatal("revoked connection used admin_api")
	}
}

// The panel and `bezhands full api` use the same public admin tool route.
func TestAdminMCPToolDesktopScreenUsesTheEphemeralRoute(t *testing.T) {
	s := adminAPIServer(t)
	defer s.Close()
	const body = `{"target":"hub","method":"tools/call","name":"desktop_screen","arguments":{"machine":"shell:missing","session":"window","action":"frame"}}`
	req := httptest.NewRequest(http.MethodPost, "/admin/api/mcp/tool", bytes.NewBufferString(body))
	req.Header.Set("Authorization", "Bearer ctl")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("desktop screen bridge did not return an ephemeral MCP result: %d %s", rec.Code, rec.Body.String())
	}
	var reply struct {
		Result struct {
			ResultType        string `json:"resultType"`
			StructuredContent struct {
				Problem string `json:"problem"`
			} `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if reply.Result.ResultType != "complete" || reply.Result.StructuredContent.Problem != "offline" {
		t.Fatalf("desktop screen bridge did not preserve the provider's refusal: %s", rec.Body.String())
	}
}

func TestAdminMCPToolListsAndCallsHubTools(t *testing.T) {
	s := adminAPIServer(t)
	defer s.Close()
	call := func(token, body string) (map[string]any, int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/admin/api/mcp/tool", bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		var decoded map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
			t.Fatalf("%d %s", rec.Code, rec.Body.String())
		}
		return decoded, rec.Code
	}
	listed, status := call("ctl", `{"target":"hub","method":"tools/list"}`)
	names := listedToolNames(listed)
	if status != 200 || !containsString(names, "status") || !containsString(names, adminAPITool) {
		t.Fatalf("hub tools/list: %d %v", status, listed)
	}
	called, status := call("ctl", `{"target":"hub","method":"tools/call","name":"status","arguments":{}}`)
	if envelope := mapValue(called["result"]); status != 200 || envelope["server_id"] != "hub" || envelope["status"] != "completed" {
		t.Fatalf("hub tools/call: %d %v", status, called)
	}
	refused, status := call("ctl", `{"target":"hub","method":"tools/call","name":"no_such_tool","arguments":{}}`)
	if status == 200 {
		t.Fatalf("unknown hub tool accepted: %v", refused)
	}
	ordinary, _, err := s.issueManagedMCPToken("ordinary", 7, "https://hub.example", "https://hub.example")
	if err != nil {
		t.Fatal(err)
	}
	listed, _ = call(ordinary, `{"target":"hub","method":"tools/list"}`)
	if containsString(listedToolNames(listed), adminAPITool) {
		t.Fatal("ordinary connection sees admin_api")
	}
	if _, status := call(ordinary, `{"target":"hub","method":"tools/call","name":"admin_api","arguments":{"method":"GET","path":"/admin/api/settings"}}`); status != 403 {
		t.Fatalf("ordinary connection called admin_api through the panel route: %d", status)
	}
}
