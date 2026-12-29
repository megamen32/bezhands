package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/megamen32/gptadmin/go-shellmcp/connectionrights"
)

func TestStandbyAppRefresh(t *testing.T) {
	s, key, clock := spareNode(t)
	home := New(Config{OAuthClientSecret: "home-secret", PublicOrigin: "https://hub.example", MCPResource: "https://hub.example"})
	b, _ := s.connectionRights.current()
	home.accessProfiles["limited"] = b.Profiles["limited"]
	const raw = "gptr_app_random"
	const binding = oauthBindingPrefix + "demo"
	home.oauthClients["client"] = oauthClientMetadata{}
	home.oauthClients[binding] = oauthClientMetadata{RegistrationID: "client", ProfileID: "limited"}
	home.managedMCP["app"] = managedMCPToken{ID: "app", ConnectionID: "demo", ClientID: "client", OAuthBindingID: binding, TokenKind: "oauth_refresh", TokenDigest: tokenDigest(raw), Scope: "gptadmin.read gptadmin.exec", Audience: "https://hub.example", ExpiresAt: clock.Add(2 * time.Hour).Unix()}
	signer, _ := connectionrights.SigningKey("home-secret")
	subject := connectionrights.SubjectOf(connectionrights.KindOAuth, binding)
	grants := map[connectionrights.Subject]connectionGrant{subject: {machines: []string{"outside-a"}, digests: []string{tokenDigest(raw)}}}
	sign := func(prev connectionRecords) connectionRecords {
		records, err := signConnectionGrants(signer, prev, grants, connectionRightsClock{generation: 1, now: *clock, ttl: 3 * time.Hour})
		if err != nil {
			t.Fatal(err)
		}
		return records
	}
	records := sign(nil)
	home.connectionRights.install(connectionRightsBundle{Key: b.Key}, key, records, *clock)
	offered := home.offerStandby("spare", "")
	offered.Machines = b.Machines
	s.connectionRights.install(offered, key, records, *clock)
	refresh := func(token, client string, want int) string {
		t.Helper()
		form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {token}, "client_id": {client}}
		r := httptest.NewRequest("POST", "/oauth/token", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.SetBasicAuth("client", "ignored")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("refresh %d: %s", w.Code, w.Body.String())
		}
		if want != 200 {
			var rejection map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &rejection); err != nil || rejection["error"] != "invalid_grant" {
				t.Fatalf("unexpected refresh rejection: %s", w.Body.String())
			}
			for _, field := range []string{"access_token", "refresh_token"} {
				if _, present := rejection[field]; present {
					t.Fatalf("rejected refresh returned %s", field)
				}
			}
			return ""
		}
		var reply map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		if _, ok := reply["refresh_token"]; ok || reply["expires_in"] != float64(3600) {
			t.Fatal("unexpected rotation or lifetime")
		}
		return reply["access_token"].(string)
	}
	access := refresh(raw, "client", 200)
	refresh(raw, "", 200)
	refresh(raw+"x", "client", 400)
	refresh(raw, "other", 400)
	check := func(h *Server, token string, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", "/mcp-relay/call", strings.NewReader(`{"target":"shell:outside-a","tool":"system_inspect","arguments":{}}`))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.Handler().ServeHTTP(w, r)
		if w.Code != want || want == 401 && w.Header().Get("WWW-Authenticate") == "" {
			t.Fatalf("relay %d %v %s", w.Code, w.Header(), w.Body.String())
		}
	}
	check(s, access, 403)
	check(home, access, 401)
	homeAccess, err := home.issueOAuthConnectionToken(home.managedMCP["app"])
	if err != nil {
		t.Fatal(err)
	}
	check(s, homeAccess, 401)
	check(s, access+"x", 401)
	poll := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/queue/outside-a?connection_rights=1&durable_accept=1&protected_output=1&local_filter=1&receipt_redaction=1&timeout=0&server_id="+outsideKey.id+"&public_key="+outsideKey.public+"&fingerprint="+url.QueryEscape(outsideKey.fingerprint), nil)
		r.Header.Set("Authorization", "Bearer shell-secret")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	poll()
	r := httptest.NewRequest("POST", "/mcp-relay/call", strings.NewReader(`{"target":"shell:outside-a","tool":"shell_exec","background":true,"arguments":{"argv":["true"]}}`))
	r.Header.Set("Authorization", "Bearer "+access)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("command %d %s", w.Code, w.Body.String())
	}
	delivery := poll()
	if !strings.Contains(delivery.Body.String(), tokenDigest(raw)) {
		t.Fatalf("missing app proof: %s", delivery.Body.String())
	}
	*clock = clock.Add(time.Hour)
	check(s, access, 401)
	access = refresh(raw, "client", 200)
	delete(grants, subject)
	s.connectionRights.install(offered, key, sign(records), *clock)
	refresh(raw, "client", 400)
	check(s, access, 401)
	*clock = clock.Add(time.Hour)
	s.connectionRights.install(offered, key, records, *clock)
	refresh(raw, "client", 400)
}

// The owner's own chat has no profile at home. It must still work without
// home, and so must an app whose profile limits folders.
func TestStandbyAppBindings(t *testing.T) {
	t.Setenv("GPTADMIN_GREPMESH_READ_GRANT", `{"profile":"owner","target":"shell:outside-a","roots":["/srv/files"]}`)
	s, _, clock := spareNode(t)
	owner := AccessProfile{ID: "owner-superuser", Version: 1, AccessMode: accessModeFull, ApprovalMode: "bounded_autonomous", AllowedTargets: []string{"*"}, AllowedTools: []string{"*"}, InspectAllFiles: true}
	folders := AccessProfile{ID: "folders", Version: 1, AccessMode: accessModeFull, ApprovalMode: "bounded_autonomous", AllowedTargets: []string{"*"}, AllowedTools: []string{"*"}, ReadRoots: &[]string{"/allowed"}}
	home := New(Config{OAuthClientSecret: "home-secret", PublicOrigin: "https://hub.example", MCPResource: "https://hub.example"})
	home.accessProfiles[owner.ID], home.accessProfiles[folders.ID] = owner, folders
	home.oauthClients["client"] = oauthClientMetadata{}
	grants := map[connectionrights.Subject]connectionGrant{}
	for name, app := range map[string]oauthClientMetadata{
		"chat": {Role: "owner"}, "folders": {Role: "client", ProfileID: "folders", Onboarded: true}, "unfinished": {Role: "client", Onboarded: true},
	} {
		app.RegistrationID = "client"
		binding := oauthBindingPrefix + name
		home.oauthClients[binding] = app
		home.managedMCP[name] = managedMCPToken{ID: name, ConnectionID: name, ClientID: "client", OAuthBindingID: binding, TokenKind: "oauth_refresh",
			TokenDigest: tokenDigest("gptr_" + name + "_x"), Scope: "gptadmin.read gptadmin.exec", Audience: "https://hub.example", ExpiresAt: clock.Add(2 * time.Hour).Unix()}
		grants[connectionrights.SubjectOf(connectionrights.KindOAuth, binding)] = connectionGrant{machines: []string{"*"}, digests: []string{tokenDigest("gptr_" + name + "_x")}}
	}
	home.managedMCP["key"] = managedMCPToken{ID: "key", ClientID: "key", Scope: "gptadmin.read gptadmin.exec", AccessMode: accessModeFull}
	signer, _ := connectionrights.SigningKey("home-secret")
	records, err := signConnectionGrants(signer, nil, grants, connectionRightsClock{generation: 1, now: *clock, ttl: 3 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := s.connectionRights.current()
	home.connectionRights.install(connectionRightsBundle{Key: b.Key}, s.connectionRights.key, records, *clock)
	offered := home.offerStandby("spare", "")
	offered.Machines = b.Machines
	s.connectionRights.install(offered, s.connectionRights.key, records, *clock)
	if offered.Bindings["key"].ProfileID != owner.ID || offered.Profiles[owner.ID].InspectAllFiles || !home.accessProfiles[owner.ID].InspectAllFiles {
		t.Fatalf("offered: %+v", offered.Bindings)
	}
	if _, found := offered.Apps["unfinished"]; found {
		t.Fatal("an app without its profile was offered")
	}
	signIn := func(name string) *http.Request {
		t.Helper()
		r := httptest.NewRequest("POST", "/oauth/token", strings.NewReader(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"gptr_" + name + "_x"}, "client_id": {"client"}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		var reply map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || w.Code != 200 {
			t.Fatalf("%s: %d %s", name, w.Code, w.Body.String())
		}
		var seen *http.Request
		w = httptest.NewRecorder()
		r = httptest.NewRequest("POST", "/mcp-relay/call", nil)
		r.Header.Set("Authorization", "Bearer "+firstString(reply, "access_token"))
		s.requireCtl(func(_ http.ResponseWriter, r *http.Request) { seen = r })(w, r)
		if seen == nil {
			t.Fatalf("%s: access refused: %d %s", name, w.Code, w.Body.String())
		}
		return seen
	}
	chat := signIn("chat")
	if err := authorizeToolCall(chat, "shell:outside-a", "shell_exec"); err != nil || requestAccessMode(chat) != accessModeFull {
		t.Fatalf("the owner's chat is limited: %v", err)
	}
	read := map[string]any{"action": "read_file", "path": "/allowed/data"}
	search := map[string]any{"ref": "outside-a-GrepMesh", "name": "search", "arguments": map[string]any{"query": "x"}}
	for name, call := range map[string]struct {
		r    *http.Request
		tool string
		args map[string]any
	}{"chat search": {chat, "mcp_call", search}, "folder read": {signIn("folders"), "system_inspect", read}} {
		policy, err := s.toolFilesystemACL(call.r, "shell:outside-a", call.tool, call.args)
		if err != nil || policy == nil {
			t.Fatalf("%s: no policy: %v", name, err)
		}
		policy.JobID = "job"
		job := &shellJob{ID: "job", Server: "outside-a", ToolName: call.tool, Arguments: call.args, FilesystemACL: policy, Caller: taskCallerFromRequest(call.r)}
		if err := s.validateFilesystemACLJobLocked(job, policy.ArgumentsSHA256); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		job.Caller.ConnectionID = "other"
		if s.validateFilesystemACLJobLocked(job, policy.ArgumentsSHA256) == nil {
			t.Errorf("%s: another connection accepted", name)
		}
	}
	if policy, err := s.toolFilesystemACL(chat, "shell:outside-a", "system_inspect", read); err != nil || policy != nil {
		t.Fatalf("ordinary read by the owner's chat: %v %v", policy, err)
	}
}
