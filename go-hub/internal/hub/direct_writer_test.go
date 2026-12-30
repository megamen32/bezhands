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

	"github.com/megamen32/gptadmin/go-hub/internal/hub/controlstore"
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

// A client sends its key to an address from the list, so only a candidate of
// the signed list gets one in, and only its own.
func TestOnlySignedCandidatesNameAddressesForClients(t *testing.T) {
	a, b, c := newExchangeNode(t, "a"), newExchangeNode(t, "b"), newExchangeNode(t, "c")
	for _, n := range []exchangeNode{a, b, c} {
		n.cfg.NodePublicURL = "https://" + n.ordered.id + ".example"
		n.store.BindRoster(func() controlstore.RosterState {
			return controlstore.RosterState{Serial: 1, Members: map[string]bool{"a": true, "b": true, "c": true}}
		})
	}
	a.membership = &nodeMembershipState{Nodes: map[string]*nodeMember{"mac": {NodeID: "mac", State: nodeStateReady,
		LeaseExpires: time.Now().Add(time.Hour), Endpoints: []string{"https://mac.example"}}}}
	var traffic exchangeTraffic
	meet := func(from exchangeNode, id string, to exchangeNode, name string) {
		t.Helper()
		if err := from.exchangeOrdered(t.Context(), id, to.link(name, &traffic)); err != nil {
			t.Fatal(err)
		}
	}
	meet(a, "b", b, "a")
	if got := a.memberWriterCandidates(); got != nil {
		t.Fatalf("c is not heard yet, clients must keep their list: %v", got)
	}
	meet(c, "a", a, "c") // the answering side learns the address as well
	if got := a.memberWriterCandidates(); !slices.Equal(got, []string{"https://a.example", "https://b.example", "https://c.example"}) {
		t.Fatal(got)
	}
	// 1.2.7.8 sends no address. It is heard, and simply absent from the list.
	b.cfg.NodePublicURL = ""
	meet(a, "b", b, "a")
	if got := a.memberWriterCandidates(); !slices.Equal(got, []string{"https://a.example", "https://c.example"}) {
		t.Fatal(got)
	}
	if got := (&Server{}).memberWriterCandidates(); got != nil {
		t.Fatal(got)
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
	if err := os.WriteFile(cfg.NodeIdentityFile, orderedJSON(nodeIdentity{NodeID: "client", NodeKey: "fixture", WriterID: "home",
		WriterURL: "https://old.example", WriterCandidates: known}), 0600); err != nil {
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

// The role came to this node while it was still looking for the former
// coordinator at the next address.
func TestNewCoordinatorSurvivesItsOwnSearch(t *testing.T) {
	writer, _, _, _ := bearerAdmissionNodes(t)
	orderedMemberFixtureView(t, writer, "member-mesh")
	if origin, client := writer.memberWriterRoute(http.DefaultClient); origin != "" || client != nil {
		t.Fatal("the fixture does not lead")
	}
	writer.memberCandidate = "https://former.example"
	writer.membershipMemberTick(http.DefaultClient, false)
	if writer.memberCandidate != "" {
		t.Fatal("the coordinator will ask the former one after its own term")
	}
}
