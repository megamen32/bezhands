package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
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
	if err != nil || foreignKey.Load() || recovered.Load() < 2 || !strings.Contains(string(out), `"membership_problem":"candidate control source differs`) || !strings.Contains(string(out), "membership heartbeat failed") {
		t.Fatalf("%v foreign=%v recovered=%d %.1200s", err, foreignKey.Load(), recovered.Load(), out)
	}
}
