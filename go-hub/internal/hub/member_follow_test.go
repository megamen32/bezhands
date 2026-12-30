package hub

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/megamen32/gptadmin/go-hub/internal/hub/controlstore"
)

func healthyWriter(t *testing.T, source string) string {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("the search sent the node's key")
		}
		fmt.Fprintf(w, `{"ok":true,"role":"writer","control_source":%q,"ordered":{"writable":true}}`, source)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

// A voter tied to the first coordinator's address was cut off for as long as
// another node led, although MeshD told it who that was.
func TestPinnedVoterFollowsTheCoordinator(t *testing.T) {
	mesh := &ingressMesh{coordinator: "c", roster: ingressRoster}
	s := ingressServer(t, mesh, "b", 7)
	coordinator := healthyWriter(t, "home")
	const first = "http://127.0.0.1:9"
	s.cfg.AuthSourceID, s.cfg.NodeSeedURL, s.cfg.NodeWriterConnectTo = "home", first, "::1"
	s.nodeIdentity = &nodeIdentity{NodeID: "b", NodeKey: "key", WriterID: "home", WriterURL: healthyWriter(t, "foreign")}
	s.ordered.OrderedLwwStore = newExchangeNode(t, "b").store
	s.ordered.BindRoster(func() controlstore.RosterState {
		return controlstore.RosterState{Serial: 1, Members: map[string]bool{"a": true, "b": true, "c": true}}
	})
	s.ordered.sync.with("c", func(p *orderedPeerSync) { p.met, p.url = true, coordinator })
	if got := s.memberWriterURL(); got != first {
		t.Fatalf("starts at %s", got)
	}
	s.findMemberWriter(first, "heartbeat refused")
	if s.memberCandidate != coordinator {
		t.Fatalf("found %q, the coordinator is at %s", s.memberCandidate, coordinator)
	}
	// The pin is the first coordinator's: nothing listens there.
	client := newNodeMembershipClient(s.cfg.NodeWriterConnectTo, &s.foundWriter)
	defer client.CloseIdleConnections()
	if _, err := getNodeJSON(client, coordinator, "", 1<<10); err != nil {
		t.Fatalf("the found address went to the pinned one: %v", err)
	}
	s.memberRoute = coordinator
	if s.memberQueuePeerClient(coordinator, true) != s.nodePeerClient {
		t.Fatal("the executor's queue went to the pinned address")
	}
	// Elected itself, it has nobody to look for.
	s.memberCandidate = ""
	mesh.elect("b")
	if s.findMemberWriter(coordinator, "heartbeat refused"); s.memberCandidate != "" {
		t.Fatalf("the coordinator looks for %q", s.memberCandidate)
	}
}

// A client of 1.2.7.8 was given one node's own address and holds no list. The
// address it was set up with still leads to the coordinator.
func TestClientReturnsToTheAddressItWasSetUpWith(t *testing.T) {
	shared := healthyWriter(t, "home")
	s := &Server{cfg: FromEnv()}
	s.cfg.AuthMode, s.cfg.AuthSourceID, s.cfg.NodeSeedURL, s.cfg.NodeWriterConnectTo = "reader", "home", shared, ""
	const former = "http://127.0.0.1:9"
	s.nodeIdentity = &nodeIdentity{NodeID: "mac", NodeKey: "key", WriterID: "home", WriterURL: former}
	if s.findMemberWriter(former, "refused"); s.memberCandidate != shared {
		t.Fatalf("found %q", s.memberCandidate)
	}
}

// Members keep the address they get, so a successor must not hand out its own
// in place of the one that follows the role.
func TestSuccessorKeepsTheSharedAddress(t *testing.T) {
	const shared, a, b = "https://hub.example", "https://a.example", "https://b.example"
	n := newExchangeNode(t, "b")
	n.store.BindRoster(func() controlstore.RosterState {
		return controlstore.RosterState{Serial: 1, Members: map[string]bool{"a": true, "b": true}}
	})
	n.cfg.AuthMode, n.cfg.AuthSourceID, n.cfg.NodePublicURL = "reader", "home", b
	for _, tc := range []struct{ name, enrolled, known, peer, want string }{
		{"own address replaced", b, shared, a, shared},
		{"the first coordinator's word stands", shared, b, a, shared},
		{"no shared address in this network", b, a, a, b},
		{"every node states the shared one", b, b, b, b},
		{"never a member", b, "", a, b},
	} {
		n.nodeIdentity = &nodeIdentity{WriterID: "home", WriterURL: tc.known}
		n.ordered.sync.with("a", func(p *orderedPeerSync) { p.met, p.url = true, tc.peer })
		if got := n.sharedWriterURL(tc.enrolled); got != tc.want {
			t.Errorf("%s: %s", tc.name, got)
		}
	}
	if got := (&Server{}).sharedWriterURL(b); got != b {
		t.Fatal(got)
	}
}

// A disk that stops again after every return would move the role each time.
func TestEachReturnToAStoppingDiskTakesLonger(t *testing.T) {
	s, mesh := coordinatorMesh(t)
	var yield roleYield
	now := time.Now()
	stall := func(after time.Duration) time.Duration {
		now = now.Add(after)
		yield.step(t.Context(), s.ordered.mesh, orderedYieldAfter+time.Second, now)
		mesh.mu.Lock()
		defer mesh.mu.Unlock()
		return mesh.withdrawn[len(mesh.withdrawn)-1]
	}
	var holds []time.Duration
	for _, after := range []time.Duration{0, orderedYieldRenew, 6 * time.Minute, orderedYieldRenew, 11 * time.Minute, 21 * time.Minute, 41 * time.Minute, 61 * time.Minute, 3 * time.Hour} {
		holds = append(holds, stall(after)/time.Minute)
	}
	if want := []time.Duration{5, 5, 10, 10, 20, 40, 60, 60, 5}; !slices.Equal(holds, want) {
		t.Fatalf("minutes away %d, want %d", holds, want)
	}
}

// Both servers that ever led carry two rows under one name: their enrollment
// and the row a coordinator writes for itself. The second one closed the
// server's queue as soon as somebody else led.
func TestFormerCoordinatorKeepsItsQueue(t *testing.T) {
	const name, executor = "shell:former", "executor-former"
	enrolled := &nodeMember{NodeID: "member-former", Name: name, State: nodeStateReady, Capabilities: []string{"executor"},
		KeyHash: hashNodeSecret("key"), LocalID: executor, LocalFingerprint: "fp"}
	leftover := &nodeMember{NodeID: executor, Name: name, State: nodeStateOffline, Capabilities: []string{"executor"}}
	s := New(Config{ConfigDir: t.TempDir()})
	defer s.Close()
	s.membership = &nodeMembershipState{Nodes: map[string]*nodeMember{enrolled.NodeID: enrolled, executor: leftover}}
	owner := func() (*executorEnrollment, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.executorEnrollmentLocked(name)
	}
	if got, err := owner(); err != nil || got == nil || got.NodeID != enrolled.NodeID {
		t.Fatalf("another node leads: %+v %v", got, err)
	}
	// The same rows while it leads itself, seen from inside.
	s.nodeIdentity = &nodeIdentity{NodeID: enrolled.NodeID}
	s.localExecutors = map[string]map[string]string{name: {"server_id": executor, "fingerprint": "fp", "public_key": "public"}}
	if got, err := owner(); err != nil || got == nil || got.NodeID != enrolled.NodeID {
		t.Fatalf("it leads: %+v %v", got, err)
	}
	s.localExecutors, s.nodeIdentity = map[string]map[string]string{}, nil
	for what, change := range map[string]func(row *nodeMember){
		"a row with a credential of its own": func(row *nodeMember) { row.KeyHash = hashNodeSecret("other") },
		"another executor":                   func(row *nodeMember) { row.LocalFingerprint = "other" },
		"another id":                         func(row *nodeMember) { row.LocalID = "other" },
	} {
		saved := *leftover
		change(leftover)
		if got, err := owner(); err == nil {
			t.Errorf("%s still disputes the name, got %+v", what, got)
		}
		*leftover = saved
	}
}

// An enrolled server that takes the role lives on in the row it has.
func TestSuccessorWritesNoSecondRow(t *testing.T) {
	const name, executor = "shell:next", "executor-next"
	s := New(Config{ConfigDir: t.TempDir()})
	defer s.Close()
	enrolled := &nodeMember{NodeID: "member-next", Name: name, State: nodeStateOffline, Capabilities: []string{"executor"},
		KeyHash: hashNodeSecret("key"), LocalID: executor}
	s.membership = &nodeMembershipState{Nodes: map[string]*nodeMember{enrolled.NodeID: enrolled}}
	s.nodeIdentity, s.authLocalID = &nodeIdentity{NodeID: enrolled.NodeID}, executor
	s.localExecutors = map[string]map[string]string{name: {"server_id": executor}}
	s.claimWriterMembership()
	if len(s.membership.Nodes) != 1 || enrolled.State != nodeStateReady || !enrolled.LeaseExpires.After(s.now()) {
		t.Fatalf("%+v", s.membership.Nodes)
	}
	// Nobody else renews that row while it leads.
	enrolled.LeaseExpires = s.now().Add(-time.Second)
	if !leadUnderEnrolledRow(enrolled, s.now()) || leadUnderEnrolledRow(enrolled, s.now()) {
		t.Fatal("the lease is renewed once, when it runs out")
	}
	s.nodeIdentity = nil
	s.ensureWriterSelfEntry()
	if s.membership.Nodes[executor] == nil {
		t.Fatal("a coordinator that never joined still needs its own row")
	}
}
