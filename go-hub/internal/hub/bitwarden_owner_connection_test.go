package hub

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	bw "github.com/megamen32/gptadmin/go-hub/internal/bitwarden/bitwardentest"
)

// The owner's own chats (claude.ai, ChatGPT) sign in through OAuth and carry
// no profile. They must see the synced logins like any other full connection.

func connectionCall(t *testing.T, s *Server, connection, tool, arguments string) string {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `","arguments":` + arguments + `}}`
	req := httptest.NewRequest(http.MethodPost, "https://hub.example/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+toolSwitchToken(t, s, connection))
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec.Body.String()
}

// ownerProfile adds the unrestricted owner profile every real hub has.
func ownerProfile(t *testing.T, s *Server) {
	t.Helper()
	w := accessProfileTestRequest(t, s, "PUT", "/admin/api/access-profiles/owner-superuser", map[string]any{"id": "owner-superuser", "name": "Owner",
		"access_mode": "full", "approval_mode": approvalModeUnrestricted, "allowed_targets": []string{"*"}, "allowed_tools": []string{"*"}}, map[string]string{"If-Match": "*"})
	if w.Code != 200 {
		t.Fatalf("owner profile: %d %s", w.Code, w.Body.String())
	}
}

func addConnection(t *testing.T, s *Server, id string, client oauthClientMetadata) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	client.CreatedAt = s.now().Unix()
	s.oauthClients[id] = client
	if err := s.saveOAuthClientsStateLocked(); err != nil {
		t.Fatal(err)
	}
}

func TestBitwardenLoginIsUsableByTheOwnersOwnChat(t *testing.T) {
	acc := bw.Accounts(t)[0]
	f := bw.New(t, acc)
	s := bitwardenServerForTest(t, f, acc)
	ownerProfile(t, s)
	addConnection(t, s, "owner-chat", oauthClientMetadata{Role: "owner"})
	syncRound(t, s)

	if list := connectionCall(t, s, "owner-chat", "secret_status", `{}`); !strings.Contains(list, bitwardenShared) {
		t.Fatalf("the owner's chat does not list the synced login: %.400s", list)
	}
	for _, step := range []string{`"generate":true`, `"promote":true`} {
		if out := connectionCall(t, s, "owner-chat", "secret_request", `{"name":"`+bitwardenShared+`",`+step+`}`); strings.Contains(out, `"failed"`) {
			t.Fatalf("%s: %.400s", step, out)
		}
	}
	syncRound(t, s)
	if password, _ := bitwardenPassword(t, f, acc, "c-shared"); password == "shared-old-pass" {
		t.Fatal("the password changed by the owner's chat did not reach Bitwarden")
	}
}

func TestBitwardenLoginStaysHiddenFromOtherConnectionsWithoutAProfile(t *testing.T) {
	acc := bw.Accounts(t)[0]
	f := bw.New(t, acc)
	s := bitwardenServerForTest(t, f, acc)
	ownerProfile(t, s)
	addConnection(t, s, "admin-chat", oauthClientMetadata{Role: "admin"})
	addConnection(t, s, "plain-chat", oauthClientMetadata{Role: "client"})
	addConnection(t, s, "owner-without-secrets", oauthClientMetadata{Role: "owner", SecretSet: "none"})
	syncRound(t, s)
	for _, id := range []string{"admin-chat", "plain-chat", "owner-without-secrets"} {
		if list := connectionCall(t, s, id, "secret_status", `{}`); strings.Contains(list, bitwardenShared) {
			t.Fatalf("%s lists the synced login", id)
		}
	}
}

func TestSecretOwnersFor(t *testing.T) {
	for _, c := range []struct {
		set  string
		own  []string
		want []string
	}{
		{"", []string{"vault:profile:ops"}, []string{"me", "vault:profile:ops", sharedVault}},
		{"", nil, []string{"me", sharedVault}},
		{"none", []string{"vault:profile:ops"}, []string{"me"}},
		{"shared", []string{"vault:profile:ops"}, []string{"me", sharedVault}},
		{"set-1", nil, []string{"me", "set-1"}},
	} {
		if got := secretOwnersFor("me", c.set, c.own...); !reflect.DeepEqual(got, c.want) {
			t.Errorf("set %q own %v: %v, want %v", c.set, c.own, got, c.want)
		}
	}
}
