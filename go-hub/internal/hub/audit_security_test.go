package hub

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ownerPage answers calls of one signed-in browser to the page «Секреты».
func ownerPage(t *testing.T, s *Server, session time.Duration) func(body map[string]any, want int) map[string]any {
	t.Helper()
	cookies := map[string]*http.Cookie{adminSessionCookieName: {Name: adminSessionCookieName, Value: s.signAdminSession(time.Now().Add(3*time.Hour + session))}}
	return func(body map[string]any, want int) map[string]any {
		t.Helper()
		raw, _ := json.Marshal(body)
		r := httptest.NewRequest("POST", "https://hub.example/admin/api/secrets", bytes.NewReader(raw))
		r.Header.Set("Origin", "https://hub.example")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("User-Agent", "Test Browser")
		r.Header.Set("X-Forwarded-For", "203.0.113.7")
		for _, c := range cookies {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s: %d want %d", body["action"], w.Code, want)
		}
		for _, c := range w.Result().Cookies() {
			cookies[c.Name] = c
		}
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
}

func auditNamed(t *testing.T, s *Server, name string) []map[string]any {
	t.Helper()
	events, err := s.auditSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	out := []map[string]any{}
	for _, event := range events {
		if event.Name == name {
			out = append(out, event.Fields)
		}
	}
	return out
}

func auditPage(t *testing.T, s *Server, query string) []string {
	t.Helper()
	w := httptest.NewRecorder()
	s.adminAudit(w, httptest.NewRequest("GET", "/admin/api/audit?"+query, nil))
	var page struct{ Events []auditEvent }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil {
		t.Fatalf("%s: %d", query, w.Code)
	}
	names := []string{}
	for _, event := range page.Events {
		names = append(names, event.Name)
	}
	return names
}

func TestRevealingASecretRecordsAddressAndBrowser(t *testing.T) {
	var journal bytes.Buffer
	log.SetOutput(&journal)
	defer log.SetOutput(os.Stderr)
	s := decoyTestServer(t)
	addVaultSecret(t, s, "shared", "plain-name", "plain-value-1")
	addVaultSecret(t, s, "decoy", "bait-name", "bait-value-1")
	page := ownerPage(t, s, 0)
	refs := map[string]string{}
	for _, v := range sliceValue(page(map[string]any{"action": "list"}, 200)["items"]) {
		refs[firstString(mapValue(v), "name")] = firstString(mapValue(v), "secret_ref")
	}
	for _, name := range []string{"plain-name", "bait-name"} {
		page(map[string]any{"action": "reveal_begin", "ref": refs[name]}, 200)
		page(map[string]any{"action": "reveal", "ref": refs[name], "password": "wrong"}, 403)
		page(map[string]any{"action": "reveal_begin", "ref": refs[name]}, 200)
		page(map[string]any{"action": "reveal", "ref": refs[name], "password": "synthetic"}, 200)
	}
	for _, event := range []string{"vault_reveal", "vault_reveal_denied"} {
		got := auditNamed(t, s, event)
		if len(got) != 2 {
			t.Fatalf("%s: %d records", event, len(got))
		}
		for i, fields := range got {
			if fields["user_agent"] != "Test Browser" || fields["x_forwarded_for"] != "203.0.113.7" || firstString(fields, "vault_id") == "" {
				t.Errorf("%s does not say from where: %v", event, fields)
			}
			if (fields["decoy"] == true) != (i == 1) {
				t.Errorf("%s: wrong decoy mark: %v", event, fields["decoy"])
			}
		}
		if strings.Count(journal.String(), "auth_audit name="+event+" ") != 2 {
			t.Errorf("%s is not in the service log", event)
		}
	}
	// The owner looks at this page: a decoy opened here is a record, no alarm.
	if len(decoyAlarms(t, s)) != 0 || strings.Contains(journal.String(), "SECURITY") {
		t.Error("the page raised the decoy alarm")
	}
	raw, _ := os.ReadFile(s.auditStatePath())
	for _, secret := range []string{"plain-name", "plain-value-1", "bait-name", "bait-value-1", refs["plain-name"], refs["bait-name"]} {
		if strings.Contains(journal.String(), secret) || bytes.Contains(raw, []byte(secret)) {
			t.Errorf("a record holds %q", secret)
		}
	}
}

func TestOpeningTheSecretListIsRecordedOncePerSessionAndHour(t *testing.T) {
	s := decoyTestServer(t)
	now := time.Now()
	s.cfg.Now = func() time.Time { return now }
	first := ownerPage(t, s, 0)
	first(map[string]any{"action": "list"}, 200)
	first(map[string]any{"action": "list"}, 200)
	got := auditNamed(t, s, "vault_list")
	if len(got) != 1 || got[0]["user_agent"] != "Test Browser" || got[0]["x_forwarded_for"] != "203.0.113.7" {
		t.Fatalf("want one record with address and browser: %v", got)
	}
	now = now.Add(time.Hour)
	first(map[string]any{"action": "list"}, 200)
	if got := auditNamed(t, s, "vault_list"); len(got) != 2 {
		t.Fatalf("the next hour: %d records", len(got))
	}
	ownerPage(t, s, time.Minute)(map[string]any{"action": "list"}, 200)
	if got := auditNamed(t, s, "vault_list"); len(got) != 3 {
		t.Fatalf("another session: %d records", len(got))
	}
}

func TestSecurityEventsAreFoundBehindManyOrdinaryOnes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	s := New(Config{ConfigDir: t.TempDir(), AuditStateFile: path})
	defer s.Close()
	s.addSecurityAudit("admin_login_ok", map[string]any{"user_agent": "Test Browser"})
	s.addSecurityAudit("vault_reveal", map[string]any{"vault_id": "x"})
	// More than the page reads of the common file, in bytes and in events.
	noise, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	line := fmt.Sprintf("{\"time\":%q,\"name\":\"shell_result\",\"fields\":{\"pad\":%q}}\n", time.Now().Format(time.RFC3339), strings.Repeat("x", 1000))
	if _, err := noise.WriteString(strings.Repeat(line, auditHistoryReadBytes/len(line)+600)); err != nil {
		t.Fatal(err)
	}
	noise.Close()
	for i := 0; i < 600; i++ {
		s.addSecurityAudit("shell_result", nil)
	}
	if got := auditPage(t, s, "limit=500"); strings.Contains(strings.Join(got, " "), "vault_reveal") {
		t.Fatal("the fixture must push the events out of the common window")
	}
	if got := auditPage(t, s, "security=1"); strings.Join(got, " ") != "admin_login_ok vault_reveal" {
		t.Errorf("security events: %v", got)
	}
	if got := auditPage(t, s, "name=vault_reveal"); strings.Join(got, " ") != "vault_reveal" {
		t.Errorf("by name: %v", got)
	}
}

// Records written before the separate file existed are still shown.
func TestSecurityViewIncludesOlderRecordsOfTheCommonFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	if err := os.WriteFile(path, []byte(`{"time":"2026-12-26T00:00:00Z","name":"admin_login_denied"}`+"\n"+`{"time":"2026-12-26T00:00:01Z","name":"heartbeat"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := New(Config{ConfigDir: t.TempDir(), AuditStateFile: path})
	defer s.Close()
	s.addSecurityAudit("admin_login_ok", nil)
	if got := auditPage(t, s, "security=1"); strings.Join(got, " ") != "admin_login_denied admin_login_ok" {
		t.Fatalf("got %v", got)
	}
}

func TestSecurityEventNames(t *testing.T) {
	for name, want := range map[string]bool{
		"admin_login_ok": true, "admin_login_denied": true, "vault_reveal": true, "vault_list": true, "decoy_secret_used": true,
		"security_profile_changed": true, "mfa_totp_enrolled": true, "webauthn_browser_denied": true, "oauth_authorize_ok": true,
		"vault_pending": false, "shell_result": false, "ctl_auth_ok": false, "mcp_auth_ok": false, "mcp_auth_denied": false, "heartbeat": false,
	} {
		if securityEvent(name) != want {
			t.Errorf("%s: want %v", name, want)
		}
	}
}

func TestFirstInHour(t *testing.T) {
	seen := map[string]int64{}
	for i, step := range []struct {
		session string
		hour    int64
		want    bool
	}{{"a", 1, true}, {"a", 1, false}, {"b", 1, true}, {"a", 2, true}, {"a", 2, false}} {
		if got := firstInHour(seen, step.session, step.hour); got != step.want {
			t.Errorf("step %d: %v", i, got)
		}
	}
	if len(seen) != 1 {
		t.Errorf("past hours stay in memory: %v", seen)
	}
}

func TestTheSecurityWindowIsASetting(t *testing.T) {
	s := New(Config{ConfigDir: t.TempDir(), AuditStateFile: filepath.Join(t.TempDir(), "audit.jsonl")})
	defer s.Close()
	for i := 0; i < 150; i++ {
		s.addSecurityAudit("admin_login_ok", map[string]any{"n": i})
	}
	if got := auditPage(t, s, "security=1&limit=500"); len(got) != 150 {
		t.Fatalf("default window: %d", len(got))
	}
	s.mu.Lock()
	s.settings.Values["audit_security_events"] = 100
	s.mu.Unlock()
	if got := auditPage(t, s, "security=1&limit=500"); len(got) != 100 {
		t.Fatalf("window set to 100: %d", len(got))
	}
}
