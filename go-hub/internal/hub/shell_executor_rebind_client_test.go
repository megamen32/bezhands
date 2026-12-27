package hub

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	shell "github.com/megamen32/gptadmin/go-shellmcp/runtime"
)

// A machine whose stored credential was lost keeps its identity and its record:
// the installed client itself completes a replacement that the owner staged.
func TestInstalledClientCompletesCredentialReplacement(t *testing.T) {
	s := New(Config{CtlToken: "owner-token-0123456789", RegistryStateFile: filepath.Join(t.TempDir(), "registry.json")})
	entry := httptest.NewServer(s.Handler())
	t.Cleanup(entry.Close)
	dir := t.TempDir()
	client := func(credential string) (stop func()) {
		c := shell.New(shell.Config{Name: "desktop", HubURL: entry.URL, Token: credential, IdentityDir: filepath.Join(dir, "identity"),
			OutboxDir: filepath.Join(dir, "outbox"), SpillDir: filepath.Join(dir, "spill"), DefaultCwd: dir, DefaultHome: dir,
			QueueEnabled: true, Mode: "long_poll", QueueTimeout: 1, QueueRetry: 50 * time.Millisecond, ExecTimeout: 20, DisableSelfUpdate: true})
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); _ = c.ListenAndServeContext(ctx) }()
		return func() { cancel(); <-done; c.StopCallbacks(); c.Close() }
	}
	owner := func(path, body string) int {
		r, _ := http.NewRequest(http.MethodPost, entry.URL+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer owner-token-0123456789")
		response, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		return response.StatusCode
	}
	machine := func() (status, credential, fingerprint string) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if a := s.agents["shell:desktop"]; a != nil {
			return a.Status, firstString(a.Meta, shellTokenHashMetaKey), firstString(a.Meta, "fingerprint")
		}
		return "", "", ""
	}
	wait := func(label string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(8 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal(label)
			}
		}
	}
	credential := func(b byte) string {
		return base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat(string(rune(b)), 32)))
	}

	stop := client(credential('a'))
	wait("the machine did not enroll", func() bool { status, _, _ := machine(); return status == "awaiting_approval" })
	s.mu.Lock()
	s.agents["shell:desktop"].Status, s.agents["shell:desktop"].Meta["approved"] = "online", true
	s.mu.Unlock()
	stop()

	_, _, fingerprint := machine()
	fresh := credential('b')
	if code := owner("/admin/api/registry-maintenance", `{"action":"stage_executor_rebind","agent_id":"shell:desktop","fingerprint":"`+fingerprint+`","credential_sha256":"`+shellTokenHash(fresh)+`"}`); code != http.StatusAccepted {
		t.Fatalf("stage: %d", code)
	}
	t.Cleanup(client(fresh))
	wait("the installed client never completed the staged replacement", func() bool { _, bound, _ := machine(); return bound == shellTokenHash(fresh) })
}
