package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Cloud OS checks connection rights the same way the admin API does: a
// read-only or profile-limited connection never reaches a Cloud OS handler.

func cloudOSIssue(t *testing.T, s *Server, mode string) (token, id string) {
	t.Helper()
	body := map[string]any{"client_id": "c-" + mode, "ttl_days": 1}
	if mode == "readonly" {
		body["access_mode"] = "readonly"
	}
	w := accessProfileTestRequest(t, s, http.MethodPost, "/admin/api/mcp/issue-token", body, nil)
	var out struct {
		TokenID     string `json:"token_id"`
		AccessToken string `json:"access_token"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		t.Fatalf("issue %s: %d %s", mode, w.Code, w.Body.String())
	}
	return out.AccessToken, out.TokenID
}

func cloudOSRightsHub(t *testing.T) *Server {
	t.Helper()
	s := New(Config{
		CtlToken: "ctl", AdminPassword: "pw", ConfigDir: t.TempDir(),
		PublicOrigin: "https://hub.example", MCPResource: "https://hub.example",
		DefaultTimeout: 20 * time.Millisecond, PollMaxTimeout: 20 * time.Millisecond,
	})
	t.Cleanup(func() { s.Close() })
	return s
}

func cloudOSRoutes() [][2]string {
	return [][2]string{
		{http.MethodGet, "/api/v1/cloud-os/computers"},
		{http.MethodPost, "/api/v1/cloud-os/computers"},
		{http.MethodPost, "/api/v1/cloud-os/computers/pair"},
		{http.MethodDelete, "/api/v1/cloud-os/computers/x"},
		{http.MethodPost, "/api/v1/cloud-os/computers/x/disconnect"},
		{http.MethodPost, "/api/v1/cloud-os/computers/x/ticket"},
		{http.MethodPost, "/api/v1/cloud-os/computers/x/heartbeat"},
		{http.MethodPost, "/api/v1/cloud-os/files/list"},
		{http.MethodPost, "/api/v1/cloud-os/files/read"},
		{http.MethodPost, "/api/v1/cloud-os/files/write"},
		{http.MethodPost, "/api/v1/cloud-os/processes/list"},
		{http.MethodPost, "/api/v1/cloud-os/processes/exec"},
		{http.MethodPost, "/api/v1/cloud-os/processes/kill"},
		{http.MethodPost, "/api/v1/cloud-os/network/connect"},
		{http.MethodGet, "/api/v1/cloud-os/shell/computers"},
		{http.MethodPost, "/api/v1/cloud-os/shell/exec"},
		{http.MethodGet, "/api/v1/cloud-os/browser/connectors"},
		{http.MethodPost, "/api/v1/cloud-os/browser/navigate"},
	}
}

func cloudOSCall(s *Server, method, path, token string) int {
	r := httptest.NewRequest(method, path, strings.NewReader(`{"http_url":"http://127.0.0.1:1"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w.Code
}

func TestCloudOSRejectsReadonlyAndProfileLimitedConnections(t *testing.T) {
	s := cloudOSRightsHub(t)
	readonly, _ := cloudOSIssue(t, s, "readonly")
	limited, limitedID := cloudOSIssue(t, s, "full")
	profile := map[string]any{"id": "narrow", "access_mode": "full", "allowed_targets": []string{"hub"}, "allowed_tools": []string{"discover"}}
	if w := accessProfileTestRequest(t, s, http.MethodPut, "/admin/api/access-profiles/narrow", profile, map[string]string{"If-Match": "*"}); w.Code != http.StatusOK {
		t.Fatalf("profile: %d %s", w.Code, w.Body.String())
	}
	bind := map[string]any{"profile_id": "narrow", "profile_version": 1, "binding_revision": 0, "confirm": true}
	if w := accessProfileTestRequest(t, s, http.MethodPut, "/admin/api/client-bindings/"+limitedID, bind, nil); w.Code != http.StatusOK {
		t.Fatalf("bind: %d %s", w.Code, w.Body.String())
	}
	for name, token := range map[string]string{"readonly": readonly, "limited": limited} {
		for _, route := range cloudOSRoutes() {
			if code := cloudOSCall(s, route[0], route[1], token); code != http.StatusForbidden {
				t.Errorf("%s %s %s = %d, want 403", name, route[0], route[1], code)
			}
		}
	}
	if n := len(s.cloudOSRegistry.List()); n != 1 {
		t.Fatalf("registry changed by rejected calls: %d computers", n)
	}
}

func TestCloudOSAdmitsOwnerCookieControlTokenAndAdminConnection(t *testing.T) {
	s := cloudOSRightsHub(t)
	if code := cloudOSCall(s, http.MethodGet, "/api/v1/cloud-os/computers", "ctl"); code != http.StatusOK {
		t.Fatalf("control token = %d", code)
	}
	full, id := cloudOSIssue(t, s, "full")
	if code := cloudOSCall(s, http.MethodGet, "/api/v1/cloud-os/computers", full); code != http.StatusForbidden {
		t.Fatalf("client-role connection = %d, want 403", code)
	}
	if w := accessProfileTestRequest(t, s, http.MethodPut, "/admin/api/client-roles/"+id, map[string]any{"role": "admin"}, nil); w.Code != http.StatusOK {
		t.Fatalf("promote: %d %s", w.Code, w.Body.String())
	}
	if code := cloudOSCall(s, http.MethodGet, "/api/v1/cloud-os/computers", full); code != http.StatusOK {
		t.Fatalf("admin full connection = %d, want 200", code)
	}
}
