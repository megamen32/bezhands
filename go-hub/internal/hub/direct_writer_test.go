package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDirectWriterRecovery(t *testing.T) {
	if dir := os.Getenv("DIRECT_READER_FIXTURE"); dir != "" {
		cfg := Config{DefaultTimeout: time.Second}
		cfg.ConfigDir, cfg.NodeIdentityFile = dir, filepath.Join(dir, "node-identity.json")
		cfg.AuthMode, cfg.AuthSourceID, cfg.MeshMode = "reader", "home", "standalone"
		cfg.NodeWriterConnectTo, cfg.NodeHeartbeatInterval = "", time.Second
		s := New(cfg)
		defer s.Close()
		s.startMembershipLoops()
		defer s.stopMembershipLoops()
		handler := s.Handler()
		for range 12 {
			time.Sleep(500 * time.Millisecond)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest("GET", "/healthz", nil))
			fmt.Println(w.Body.String())
		}
		return
	}
	var changed, foreignKey atomic.Bool
	var recovered atomic.Int32
	var candidateURL string
	var foreignURL string
	var writerURL string
	hub := func(source string, first bool) string {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if source != "home" && r.Header.Get("Authorization") != "" {
				foreignKey.Store(true)
			}
			switch r.URL.Path {
			case "/healthz":
				fmt.Fprintf(w, `{"ok":true,"role":"writer","control_source":%q,"ordered":{"writable":true}}`, source)
			case "/admin/api/nodes/heartbeat":
				if first && changed.Load() {
					http.Error(w, "demoted", 409)
					return
				}
				if first {
					changed.Store(true)
				}
				if !first && source == "home" && changed.Load() && r.Header.Get("Authorization") == "Bearer fixture" {
					recovered.Add(1)
				}
				fmt.Fprintf(w, `{"writer_id":%q,"writer_url":%q,"writer_candidates":[%q,%q]}`, source, writerURL, foreignURL, candidateURL)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(server.Close)
		return server.URL
	}
	candidateURL = hub("home", false)
	foreignURL = hub("foreign", false)
	writerURL = hub("home", true)
	dir := t.TempDir()
	raw, _ := json.Marshal(map[string]any{
		"node_id": "client", "node_key": "fixture", "writer_id": "home",
		"writer_url": writerURL,
	})
	if err := os.WriteFile(filepath.Join(dir, "node-identity.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestDirectWriterRecovery$", "-test.v")
	cmd.Env = append(os.Environ(), "DIRECT_READER_FIXTURE="+dir)
	out, err := cmd.CombinedOutput()
	if err != nil || foreignKey.Load() || recovered.Load() < 2 || !strings.Contains(string(out), "membership heartbeat failed") || !strings.Contains(string(out), "reason=candidate control source differs") {
		t.Fatalf("%v foreign=%v recovered=%d %.1200s", err, foreignKey.Load(), recovered.Load(), out)
	}
}

// The leader may name a new address at any time. It outranks the one the
// client found by itself, or a planned move would not reach that client.
func TestAddressFromTheLeaderReplacesTheFoundOne(t *testing.T) {
	const moved = "https://moved.example"
	leader := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/admin/api/nodes/heartbeat" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"writer_id":"home","writer_url":%q}`, moved)
	}))
	defer leader.Close()
	cfg := FromEnv()
	cfg.ConfigDir = t.TempDir()
	cfg.NodeIdentityFile = filepath.Join(cfg.ConfigDir, "node-identity.json")
	cfg.AuthMode, cfg.AuthSourceID, cfg.MeshMode = "reader", "home", "standalone"
	known := []string{"https://a.example", "https://b.example"}
	data, err := json.Marshal(nodeIdentity{NodeID: "client", NodeKey: "fixture", WriterID: "home",
		WriterURL: "https://old.example", WriterCandidates: known})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.NodeIdentityFile, data, 0600); err != nil {
		t.Fatal(err)
	}
	s := New(cfg)
	defer s.Close()
	s.memberRoute = leader.URL
	s.mu.Lock()
	used := s.routedIdentityLocked().WriterURL
	s.mu.Unlock()
	if used != leader.URL || s.memberWriterURL() != leader.URL {
		t.Fatalf("the found address is not in use: %s", used)
	}
	s.membershipMemberTick(leader.Client(), false)
	if got := s.memberWriterURL(); got != moved {
		t.Fatalf("client stays at %s", got)
	}
	// A leader of the previous release sends no list; the saved one stays.
	if saved := loadNodeIdentityFile(cfg.NodeIdentityFile); saved.WriterURL != moved || !slices.Equal(saved.WriterCandidates, known) {
		t.Fatalf("%+v", saved)
	}
}
