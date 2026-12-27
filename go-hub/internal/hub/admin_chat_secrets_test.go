package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// saveChatSecret stores a secret the way secret_request does for a chat.
func saveChatSecret(t *testing.T, s *Server, subject, name, value string, remember bool) string {
	t.Helper()
	_, token, err := s.secretStore.createNamedRequest(secretOwnerFingerprintValue("claim:"+subject), name, "TEST", time.Minute, false, SecretRequestMeta{Name: name, Remember: remember})
	if err != nil {
		t.Fatal(err)
	}
	saved, err := s.secretStore.ConsumeRequest(token, value)
	if err != nil {
		t.Fatal(err)
	}
	return saved.Ref
}

func adminVisibilities(result map[string]any) map[string]string {
	out := map[string]string{}
	for _, item := range sliceValue(result["items"]) {
		out[firstString(mapValue(item), "name")] = firstString(mapValue(item), "visibility")
	}
	return out
}

func TestTheAdminPageShowsSecretsSavedByChats(t *testing.T) {
	s := decoyTestServer(t)
	addVaultSecret(t, s, "decoy", "old-root-key", "worthless-value-1")
	ref := saveChatSecret(t, s, "alice", "router", "chat-value-1", true)
	once := saveChatSecret(t, s, "alice", "one-time", "chat-value-2", false)
	admin := func(fields map[string]any, code int) map[string]any {
		t.Helper()
		return vaultAdmin(t, s, fields, code)
	}
	got := adminVisibilities(admin(map[string]any{"action": "list"}, 200))
	if len(got) != 2 || got["router"] != "chat" || got["old-root-key"] != "decoy" {
		t.Fatalf("listed %v", got)
	}
	admin(map[string]any{"action": "history", "ref": ref}, 200)
	admin(map[string]any{"action": "history", "ref": once}, 404)

	cookie := &http.Cookie{Name: adminSessionCookieName, Value: s.signAdminSession(time.Now().Add(time.Hour))}
	var proof *http.Cookie
	reveal := func(action, ref, password string) (int, string) {
		body, _ := json.Marshal(map[string]any{"action": action, "ref": ref, "password": password})
		r := httptest.NewRequest("POST", "https://hub.example/admin/api/secrets", strings.NewReader(string(body)))
		r.Header.Set("Origin", "https://hub.example")
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(cookie)
		if proof != nil {
			r.AddCookie(proof)
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		for _, c := range w.Result().Cookies() {
			if c.Name == webAuthnSessionCookie {
				proof = c
			}
		}
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, firstString(out, "value")
	}
	if code, value := reveal("reveal", ref, "synthetic"); code != 403 || value != "" {
		t.Errorf("revealed without a fresh check: %d", code)
	}
	reveal("reveal_begin", ref, "")
	if code, value := reveal("reveal", ref, "wrong"); code != 403 || value != "" {
		t.Errorf("revealed with a wrong password: %d", code)
	}
	reveal("reveal_begin", ref, "")
	if code, value := reveal("reveal", ref, "synthetic"); code != 200 || value != "chat-value-1" {
		t.Errorf("reveal after the check: %d, right value %v", code, value == "chat-value-1")
	}
	if code, _ := reveal("reveal_begin", once, ""); code != 403 {
		t.Errorf("a one-time secret can be revealed: %d", code)
	}

	// Moving it would take it from the chats that use it by name.
	admin(map[string]any{"action": "update", "ref": ref, "name": "router", "visibility": "shared", "confirm": true}, 409)

	// A new value keeps the name and the owner, so the chat reads it as before.
	admin(map[string]any{"action": "replace", "ref": ref, "value": "chat-value-3", "confirm": true}, 200)
	owner := secretOwnerFingerprintValue("claim:alice")
	found := s.secretStore.Find(owner, SecretQuery{Name: "router"})
	if len(found) != 1 {
		t.Fatalf("%d records after the replacement", len(found))
	}
	if value, err := s.secretStore.Resolve(found[0].Ref, owner); err != nil || value != "chat-value-3" {
		t.Errorf("the chat does not get the new value: %v", err)
	}
	if got := adminVisibilities(admin(map[string]any{"action": "delete", "ref": found[0].Ref, "confirm": true}, 200)); len(got) != 1 {
		t.Errorf("after deleting: %v", got)
	}
}

// The list for the owner's page gives connections nothing new.
func TestAConnectionWithTheOwnerSetDoesNotSeeSecretsOfOtherChats(t *testing.T) {
	s := decoyTestServer(t)
	saveChatSecret(t, s, "alice", "router", "chat-value-1", true)
	addConnection(t, s, "other-chat", oauthClientMetadata{Role: "owner", SecretSet: "owner"})
	if list := connectionCall(t, s, "other-chat", "secret_status", `{}`); strings.Contains(list, "router") {
		t.Fatalf("another chat's secret is listed: %.300s", list)
	}
}

// A chat may save a secret with a label only, without a name or a site.
func TestTheOwnerReplacesALabelOnlyChatSecret(t *testing.T) {
	s := decoyTestServer(t)
	owner := secretOwnerFingerprintValue("claim:alice")
	save := func(label, value string) string {
		_, token, err := s.secretStore.createNamedRequest(owner, label, "TEST", time.Minute, false, SecretRequestMeta{Remember: true})
		if err != nil {
			t.Fatal(err)
		}
		saved, err := s.secretStore.ConsumeRequest(token, value)
		if err != nil {
			t.Fatal(err)
		}
		return saved.Ref
	}
	ref, other := save("Router password", "chat-value-1"), save("Router password", "chat-value-2")
	result := vaultAdmin(t, s, map[string]any{"action": "replace", "ref": ref, "value": "chat-value-3", "confirm": true}, 200)
	values := map[string]bool{}
	for _, item := range sliceValue(result["items"]) {
		if firstString(mapValue(item), "label") != "Router password" {
			t.Errorf("the label changed: %v", item)
		}
		value, err := s.secretStore.Resolve(firstString(mapValue(item), "secret_ref"), owner)
		if err != nil {
			t.Fatal(err)
		}
		values[value] = true
	}
	if len(values) != 2 || !values["chat-value-2"] || !values["chat-value-3"] {
		t.Errorf("want only the chosen secret replaced, %d left", len(values))
	}
	if value, err := s.secretStore.Resolve(other, owner); err != nil || value != "chat-value-2" {
		t.Errorf("the other secret with the same label changed: %v", err)
	}
	// The replaced record is gone, so a second attempt from an old page fails.
	vaultAdmin(t, s, map[string]any{"action": "replace", "ref": ref, "value": "chat-value-4", "confirm": true}, 409)
}
