package hub

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	bw "github.com/megamen32/gptadmin/go-hub/internal/bitwarden/bitwardentest"
)

// The owner's own chats (claude.ai, ChatGPT) sign in through OAuth and are not
// limited by a profile. They see the logins of the Bitwarden folder and no other
// shared secret.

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

// addSharedSecret stores a shared secret that has nothing to do with Bitwarden.
func addSharedSecret(t *testing.T, s *Server, name string) {
	t.Helper()
	_, token, err := s.secretStore.createNamedRequest(sharedVault, name, "GPTADMIN_SECRET", time.Minute, false, SecretRequestMeta{Name: name, Remember: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.secretStore.ConsumeRequest(token, "other-value"); err != nil {
		t.Fatal(err)
	}
}

func TestBitwardenLoginIsUsableByTheOwnersOwnChat(t *testing.T) {
	// ChatGPT is registered with the owner profile named, claude.ai without one.
	for name, client := range map[string]oauthClientMetadata{"no-profile": {Role: "owner"}, "named-profile": {Role: "owner", ProfileID: "owner-superuser"}} {
		t.Run(name, func(t *testing.T) {
			acc := bw.Accounts(t)[0]
			f := bw.New(t, acc)
			s := bitwardenServerForTest(t, f, acc)
			ownerProfile(t, s)
			addConnection(t, s, "owner-chat", client)
			syncRound(t, s)

			if list := connectionCall(t, s, "owner-chat", "secret_status", `{}`); !strings.Contains(list, bitwardenShared) {
				t.Fatalf("the owner's chat does not list the synced login: %.400s", list)
			}
			if got, err := connectionMark(t, s, "owner-chat", bitwardenShared); err != nil || got != "shared-old-pass" {
				t.Fatalf("mark gives %q, %v", got, err)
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
		})
	}
}

func TestOwnersOwnChatDoesNotReachOtherSharedSecrets(t *testing.T) {
	acc := bw.Accounts(t)[0]
	f := bw.New(t, acc)
	s := bitwardenServerForTest(t, f, acc)
	ownerProfile(t, s)
	addConnection(t, s, "owner-chat", oauthClientMetadata{Role: "owner"})
	const other = "Other-Shared"
	addSharedSecret(t, s, other)
	syncRound(t, s)

	if list := connectionCall(t, s, "owner-chat", "secret_status", `{}`); strings.Contains(list, other) {
		t.Fatal("secret_status lists it")
	}
	if got, err := connectionMark(t, s, "owner-chat", other); err == nil {
		t.Fatalf("a mark gives a value of length %d", len(got))
	}
	// The name is free for the chat: it gets a secret of its own, and the
	// shared one neither changes nor shows.
	for _, step := range []string{`"generate":true`, `"promote":true`} {
		if out := connectionCall(t, s, "owner-chat", "secret_request", `{"name":"`+other+`",`+step+`}`); strings.Contains(out, other+".old") {
			t.Fatalf("%s touched the shared secret: %.400s", step, out)
		}
	}
	if got, err := s.secretStore.ResolveRefOrName(other, sharedVault); err != nil || got != "other-value" {
		t.Fatalf("the shared secret changed: %v", err)
	}
	if got, err := connectionMark(t, s, "owner-chat", other); err != nil || got == "other-value" {
		t.Fatalf("after generate the mark does not give the chat's own secret: %v", err)
	}
}

// connectionMark resolves <secret:name> in a command the way shell_exec does.
func connectionMark(t *testing.T, s *Server, connection, name string) (string, error) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "https://hub.example/mcp", nil)
	r.Header.Set("Authorization", "Bearer "+toolSwitchToken(t, s, connection))
	if !s.mcpAuth(httptest.NewRecorder(), r) {
		t.Fatal("auth denied")
	}
	args, _, err := s.resolveSecretEnvForRequest(r, "shell:test", map[string]any{"env": map[string]any{"X": "<secret:" + name + ">"}})
	value, _ := mapValue(args["env"])["X"].(string)
	return value, err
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

func TestOwnerChatVaults(t *testing.T) {
	view := []string{"me", bitwardenView}
	for _, c := range []struct {
		chat ownerChat
		want []string
	}{{ownerChat{true, ""}, view}, {ownerChat{true, "shared"}, view}, {ownerChat{true, "none"}, []string{"me"}},
		{ownerChat{true, "set-1"}, []string{"me"}}, {ownerChat{}, []string{"me"}}} {
		if got := ownerChatVaults("me", c.chat); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%+v: %v, want %v", c.chat, got, c.want)
		}
	}
}

func TestVisibleRecordOfTheBitwardenView(t *testing.T) {
	owners := []string{"me", bitwardenView}
	for _, c := range []struct {
		owner, external string
		want            bool
	}{{"me", "", true}, {sharedVault, "bitwarden:1", true}, {sharedVault, "", false}, {decoyVault, "", false},
		{profileVault + "ops", "", false}, {setVault + "a", "", false}, {"other", "bitwarden:1", false}} {
		if got := visibleRecord(owners, map[string]string{"a": "A"}, persistedSecretRequest{OwnerFingerprint: c.owner, External: c.external}); got != c.want {
			t.Errorf("%s %q: %v", c.owner, c.external, got)
		}
	}
}
