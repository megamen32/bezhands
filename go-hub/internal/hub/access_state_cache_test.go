package hub

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

// busyAccessNode is a writer with as many keys as a hub in daily use collects.
// Its clock runs ahead of the files, so that they count as settled.
func busyAccessNode(t testing.TB, keys int) (*Server, string) {
	t.Helper()
	s := authContinuityNode(t, "writer", "")
	s.cfg.AuthSnapshotBudget = authSnapshotMaxBudget
	token, _, err := s.issueManagedMCPToken("polling-client", 30, s.cfg.PublicOrigin, s.cfg.MCPResource)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	for i := range keys {
		id := fmt.Sprintf("fixture%04d", i)
		s.managedMCP[id] = managedMCPToken{ID: id, ClientID: "client-" + id, TokenKind: "durable", TokenDigest: hashNodeSecret(id), Role: "client",
			Issuer: s.cfg.PublicOrigin, Audience: s.cfg.MCPResource, Scope: "gptadmin.read gptadmin.exec", AccessMode: accessModeFull, IssuedAt: 1, CreatedAt: 1, ExpiresAt: 1 << 40, Status: "active"}
		if i%8 != 0 {
			continue
		}
		s.oauthClients[id] = oauthClientMetadata{Role: "client", ClientName: "client " + id, RedirectURIs: []string{"https://app.example/callback/" + id}, CreatedAt: 1}
	}
	err = s.saveManagedMCPStateLocked()
	if err == nil {
		err = s.saveOAuthClientsStateLocked()
	}
	s.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.currentWriterControlBundle(); err != nil {
		t.Fatal(err)
	}
	s.cfg.Now = func() time.Time { return time.Now().Add(time.Minute) }
	return s, token
}

func managedMCPStatus(s *Server, token string) int { return mcpStatus(s.Handler(), token) }

func mcpStatus(hub http.Handler, token string) int {
	r := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	hub.ServeHTTP(w, r)
	return w.Code
}

func allocationsPerUse(t *testing.T, keys int) map[string]float64 {
	s, token := busyAccessNode(t, keys)
	hub := s.Handler()
	if got := mcpStatus(hub, token); got != http.StatusOK {
		t.Fatal(got)
	}
	out := map[string]float64{}
	for name, use := range map[string]func(){
		"request":        func() { mcpStatus(hub, token) },
		"control bundle": func() { _, _ = s.currentWriterControlBundle() },
		"signed rights":  func() { s.settledConnectionRights() },
	} {
		out[name] = testing.AllocsPerRun(5, use)
	}
	return out
}

// Parsing takes tens of allocations per key. While the files are unchanged, what
// a request costs must not depend on how many keys the hub has.
func TestUnchangedAccessFilesAreNotParsedPerRequest(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("without a change time the files are read every time")
	}
	few, many := allocationsPerUse(t, 20), allocationsPerUse(t, 850)
	for name := range few {
		t.Logf("%s: %.0f allocations with 20 keys, %.0f with 850", name, few[name], many[name])
		if many[name] > few[name]+5000 {
			t.Errorf("%s: the keys are read again", name)
		}
	}
}

func revokedCopy(t *testing.T, path, id string) []byte {
	t.Helper()
	var state managedMCPTokenState
	if err := readAccessStateJSON(path, 8<<20, &state); err != nil {
		t.Fatal(err)
	}
	record := state.Tokens[id]
	record.RevokedAt = 1
	state.Tokens[id] = record
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func onlyActiveID(t *testing.T, s *Server, token string) string {
	t.Helper()
	claims, ok := s.verifyManagedMCPToken(token)
	if !ok {
		t.Fatal("fixture token is not accepted")
	}
	return firstString(claims, "jti")
}

// Another process may revoke a key. The next request must see it, however the
// file was changed.
func TestRevocationOnDiskActsOnTheNextRequest(t *testing.T) {
	for name, write := range map[string]func(t *testing.T, path string, data []byte){
		"file replaced": func(t *testing.T, path string, data []byte) {
			next := path + ".next"
			if err := os.WriteFile(next, data, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(next, path); err != nil {
				t.Fatal(err)
			}
		},
		"edited in place with the old modification time": func(t *testing.T, path string, data []byte) {
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, token := busyAccessNode(t, 20)
			id := onlyActiveID(t, s, token)
			for range 3 {
				if got := managedMCPStatus(s, token); got != http.StatusOK {
					t.Fatal(got)
				}
			}
			path := s.managedMCPStatePath()
			write(t, path, revokedCopy(t, path, id))
			if got := managedMCPStatus(s, token); got == http.StatusOK {
				t.Fatal("a revoked key was accepted from memory")
			}
		})
	}
}

// Same size, same file, same modification time: only the change time differs.
func TestSameSizeEditInPlaceIsNoticed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte(`{"tokens":{"a":{"id":"a","scope":"one"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	files, later := &accessFileCache{}, time.Now().Add(time.Minute)
	scope := func() string {
		file, err := loadAccessJSON[managedMCPTokenState](files, path, 1<<20, later)
		if err != nil {
			t.Fatal(err)
		}
		return file.value.Tokens["a"].Scope
	}
	if scope() != "one" || scope() != "one" {
		t.Fatal("wrong first read")
	}
	time.Sleep(20 * time.Millisecond)
	if err := os.WriteFile(path, []byte(`{"tokens":{"a":{"id":"a","scope":"two"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if got := scope(); got != "two" {
		t.Fatalf("read %q after an edit in place", got)
	}
}

func TestAccessFileVersionDecision(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	written := info.ModTime()
	version := accessFileVersion{info: info, changed: written}
	for name, tc := range map[string]struct {
		version accessFileVersion
		now     time.Time
		want    bool
	}{
		"old enough":          {version, written.Add(accessFileSettleTime), true},
		"just written":        {version, written.Add(accessFileSettleTime - 1), false},
		"touched just now":    {accessFileVersion{info: info, changed: written.Add(time.Hour)}, written.Add(time.Hour), false},
		"file from tomorrow":  {version, written.Add(-24 * time.Hour), false},
		"no change time":      {accessFileVersion{info: info}, written.Add(time.Hour), false},
		"no observation":      {accessFileVersion{}, written.Add(time.Hour), false},
		"clock not available": {version, time.Time{}, false},
	} {
		if got := tc.version.settled(tc.now); got != tc.want {
			t.Errorf("%s: settled=%v", name, got)
		}
	}
	if !version.same(version) || version.same(accessFileVersion{info: info, changed: written.Add(1)}) || version.same(accessFileVersion{}) || (accessFileVersion{}).same(accessFileVersion{}) {
		t.Error("wrong comparison of versions")
	}
}

// A caller may drop or add records in the bundle it received.
func TestSnapshotCopyDoesNotReachTheNextReader(t *testing.T) {
	s, _ := busyAccessNode(t, 20)
	before, err := s.currentWriterControlBundle()
	if err != nil {
		t.Fatal(err)
	}
	want, _ := json.Marshal(before)
	clear(before.Tokens.Tokens)
	before.Clients.Clients["intruder"] = oauthClientMetadata{Role: "owner"}
	after, err := s.currentWriterControlBundle()
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := json.Marshal(after); !bytes.Equal(got, want) {
		t.Fatal("a change of one copy reached the next reader")
	}
	s.mu.Lock()
	err = s.refreshAccessStateLocked()
	_, found := s.oauthClients["intruder"]
	s.mu.Unlock()
	if err != nil || found {
		t.Fatal("a change of one copy reached the access state", err)
	}
}

func TestParallelRequestsWhileKeysChange(t *testing.T) {
	s, token := busyAccessNode(t, 20)
	var group sync.WaitGroup
	for range 4 {
		group.Go(func() {
			for range 15 {
				if got := managedMCPStatus(s, token); got != http.StatusOK {
					t.Errorf("live key refused: %d", got)
					return
				}
				if _, err := s.currentWriterControlBundle(); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	for range 5 {
		if _, _, err := s.issueManagedMCPToken("another-client", 30, s.cfg.PublicOrigin, s.cfg.MCPResource); err != nil {
			t.Fatal(err)
		}
	}
	group.Wait()
}

func BenchmarkManagedRequest(b *testing.B) {
	s, token := busyAccessNode(b, 850)
	if got := managedMCPStatus(s, token); got != http.StatusOK {
		b.Fatal(got)
	}
	hub := s.Handler()
	for b.Loop() {
		mcpStatus(hub, token)
	}
}

func BenchmarkUnchangedControlBundle(b *testing.B) {
	s, _ := busyAccessNode(b, 850)
	for b.Loop() {
		if _, err := s.currentWriterControlBundle(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSettledConnectionRights(b *testing.B) {
	s, _ := busyAccessNode(b, 850)
	for b.Loop() {
		s.settledConnectionRights()
	}
}
