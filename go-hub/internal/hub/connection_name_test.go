package hub

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestConnectionNameSaysWhoItIs(t *testing.T) {
	const id = "oauth-connection-0123456789abcdef"
	claude := []string{"https://claude.ai/api/mcp/auth_callback"}
	for name, c := range map[string]struct {
		alias, client string
		redirects     []string
		want          connectionName
	}{
		"site":                      {"", "", claude, connectionName{Name: "Claude · abcdef", App: "Claude", Site: "claude.ai"}},
		"owner name":                {"Рабочий чат", "Claude", claude, connectionName{Name: "Рабочий чат", App: "Claude", Site: "claude.ai", Named: true}},
		"default name of 1278":      {"Подключение abcdef", "", claude, connectionName{Name: "Claude · abcdef", App: "Claude", Site: "claude.ai"}},
		"local program":             {"", "Codex", []string{"http://127.0.0.1:1455/callback"}, connectionName{Name: "Codex · abcdef", App: "Codex", Site: "127.0.0.1"}},
		"unknown site":              {"", "", []string{"https://app.example/cb"}, connectionName{Name: "app.example · abcdef", App: "app.example", Site: "app.example"}},
		"a name cannot fake a site": {"", "Claude", []string{"https://chatgpt.com/cb"}, connectionName{Name: "ChatGPT · abcdef", App: "ChatGPT", Site: "chatgpt.com"}},
		"nothing known":             {"", "", nil, connectionName{Name: "Приложение · abcdef", App: "Приложение"}},
	} {
		if got := nameConnection(id, c.alias, c.client, c.redirects); got != c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}

// One sign-in is one connection, and it is found by the name of its application.
func TestConnectionListShowsOneSignInOnce(t *testing.T) {
	const origin, owner = "https://hub.example", "fixture-owner"
	const callback = "https://claude.ai/api/mcp/auth_callback"
	server := authContinuityNodeAt(t, physicalTempDir(t), "writer", "", "connection-name-node")
	t.Cleanup(func() { _ = server.Close() })
	for _, id := range []string{"signed-in", "abandoned"} {
		registerOAuthFixture(server, url.Values{"client_id": {id}, "redirect_uri": {callback}})
	}
	server.mu.Lock()
	abandoned := server.oauthClients["abandoned"]
	abandoned.FirstGrant = true
	server.oauthClients["abandoned"] = abandoned
	err := server.saveOAuthClientsStateLocked()
	server.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	code := oauthCode{ClientID: "signed-in", ConnectionID: oauthBindingPrefix + newID(), RedirectURI: callback, Resource: origin + "/mcp", Scope: "gptadmin.read offline_access"}
	if err := server.completeOAuthConnection(code); err != nil {
		t.Fatal(err)
	}
	if _, _, err := server.issueOAuthConnectionRefresh(code, origin+"/mcp", callback, nil); err != nil {
		t.Fatal(err)
	}
	w := oauthInventoryRequest(t, server, http.MethodGet, "/admin/api/clients?view=connections&q=claude", owner, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list: HTTP %d %s", w.Code, w.Body)
	}
	rows := map[string]map[string]any{}
	for _, raw := range sliceValue(decodeJSONObject(t, w.Body.String())["clients"]) {
		row := mapValue(raw)
		rows[firstString(row, "id")] = row
	}
	if len(rows) != 2 || rows[code.ConnectionID] == nil || rows["abandoned"]["unfinished"] != true || rows[code.ConnectionID]["unfinished"] == true {
		t.Fatalf("one signed-in connection and one abandoned registration expected: %v", rows)
	}
	name := firstString(mapValue(rows[code.ConnectionID]["display"]), "name")
	if known := server.connectionNames(map[string]bool{code.ConnectionID: true, "gone": true}); len(known) != 1 || known[code.ConnectionID].Name != name || name == "" {
		t.Fatalf("the journal and the list disagree: %q and %v", name, known)
	}
}

// A journal line of the registration behind a sign-in must not look like one
// more connection that the list does not have.
func TestRegistrationIsNamedAfterItsOnlySignIn(t *testing.T) {
	claude := []string{"https://claude.ai/api/mcp/auth_callback"}
	s := &Server{oauthClients: map[string]oauthClientMetadata{
		"gptadmin-one":              {RedirectURIs: claude},
		"oauth-connection-aa111111": {RegistrationID: "gptadmin-one", Alias: "Ноутбук", RedirectURIs: claude},
		"gptadmin-two":              {RedirectURIs: claude},
		"oauth-connection-bb222222": {RegistrationID: "gptadmin-two", RedirectURIs: claude},
		"oauth-connection-cc333333": {RegistrationID: "gptadmin-two", RedirectURIs: claude},
	}}
	names := s.connectionNames(map[string]bool{"gptadmin-one": true, "gptadmin-two": true})
	if got := names["gptadmin-one"].Name; got != "Ноутбук" {
		t.Fatalf("one sign-in: %q", got)
	}
	if got := names["gptadmin-two"].Name; got != "Claude, вход" {
		t.Fatalf("several sign-ins: %q", got)
	}
}

// The list an agent reads has a size limit, so names for people come only when
// the panel asks for them, and never for a connection the caller may not see.
func TestConnectionNamesComeOnlyWhenAsked(t *testing.T) {
	const origin = "https://hub.example"
	s := New(Config{CtlToken: "ctl", AdminPassword: "pw", OAuthClientSecret: "secret", PublicOrigin: origin, MCPResource: origin})
	s.oauthClients = map[string]oauthClientMetadata{
		"delegate": {Onboarded: true, ProfileID: "caller", Delegate: &oauthDelegation{ProfileID: "reader", ProfileVersion: 1}},
		"hidden":   {Role: "owner"}, "hidden-sign-in": {RegistrationID: "hidden"},
	}
	s.accessProfiles["caller"] = AccessProfile{ID: "caller", AccessMode: accessModeFull, AllowedTargets: []string{"hub"}, AllowedTools: []string{"access_clients"}}
	delegated, err := s.issueOAuthAccessToken("delegate", origin, "gptadmin.read gptadmin.exec")
	if err != nil {
		t.Fatal(err)
	}
	list := func(token, path string) map[string]any {
		r := httptest.NewRequest(http.MethodGet, origin+path, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: HTTP %d %s", path, w.Code, w.Body)
		}
		return decodeJSONObject(t, w.Body.String())
	}
	if plain := list(s.cfg.CtlToken, "/admin/api/clients"); len(plain) != 2 || plain["clients"] == nil || plain["client_count"] == nil {
		t.Fatalf("the list for agents grew: %v", plain)
	}
	named := list(s.cfg.CtlToken, "/admin/api/clients?names=1")
	if got := sliceValue(named["registrations_only"]); len(got) != 1 || got[0] != "hidden" || mapValue(named["names"])["hidden-sign-in"] == nil {
		t.Fatalf("the panel lost its names: %v", named)
	}
	narrow := list(delegated, "/admin/api/clients?names=1")
	if got := sliceValue(narrow["registrations_only"]); len(got) != 0 || mapValue(narrow["names"])["hidden"] != nil {
		t.Fatalf("a delegated connection sees what its list hides: %v", narrow)
	}
}
