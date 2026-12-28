package hub

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestExecutorEnrollmentNamesOnePhysicalOwner(t *testing.T) {
	const local = "shell:node-44"
	const remote = "shell:node-88"
	s := New(Config{ConfigDir: t.TempDir()})
	defer s.Close()
	peers := map[string]meshPeer{}
	for _, id := range []string{"n0", "n1", "n2"} {
		peers[id] = meshPeer{ID: id, NodeKeyHash: hashNodeSecret(id)}
	}
	s.peerTLS = &peerTLS{peers: peers}
	s.ordered = &orderedControl{id: "n0"}
	defer func() { s.ordered = nil }()
	nodes := map[string]*nodeMember{}
	add := func(id, target, state, localID, fingerprint string) *nodeMember {
		m := &nodeMember{NodeID: id, Name: target, State: state, LocalID: localID, LocalFingerprint: fingerprint, Capabilities: []string{"executor"}, KeyHash: peers[id].NodeKeyHash}
		nodes[id] = m
		return m
	}
	add("n0", local, nodeStateOffline, "executor-44", "fp44")
	alias44 := add("executor-44", local, nodeStateReady, "executor-44", "fp44")
	peer88 := add("n1", remote, nodeStateReady, "executor-88", "fp88")
	add("archive", remote, nodeStateDisabled, "", "")
	s.membership = &nodeMembershipState{Nodes: nodes}
	s.localExecutors = map[string]map[string]string{local: {"server_id": "executor-44", "fingerprint": "fp44", "public_key": "public44"}}
	s.localExecutorTokens = map[string]string{local: strings.Repeat("l", 32)}
	s.agents[remote] = &Agent{Status: "online", Meta: map[string]any{"approved": true, "server_id": "executor-88", "fingerprint": "fp88"}}

	owner := func(t *testing.T, target, want string) {
		t.Helper()
		s.mu.Lock()
		got, err := s.executorEnrollmentLocked(target)
		s.mu.Unlock()
		if want == "" {
			if err == nil {
				t.Errorf("%s: owner %v accepted", target, got)
			}
		} else if err != nil || got == nil || got.NodeID != want {
			t.Errorf("%s: owner=%v error=%v; want %s", target, got, err, want)
		}
	}
	t.Run("pinned local and enrolled remote", func(t *testing.T) {
		owner(t, local, "n0")
		owner(t, remote, "n1")
	})
	t.Run("conflicting live owner", func(t *testing.T) {
		for _, field := range []*string{&alias44.LocalID, &alias44.LocalFingerprint} {
			old := *field
			*field = "different"
			owner(t, local, "")
			*field = old
		}
		add("n2", remote, nodeStateReady, "executor-88", "fp88")
		defer delete(nodes, "n2")
		owner(t, remote, "")
	})
	t.Run("registry pin and enrollment", func(t *testing.T) {
		for _, field := range []*string{&peer88.LocalID, &peer88.LocalFingerprint, &peer88.KeyHash} {
			old := *field
			for _, invalid := range []string{"", "different"} {
				*field = invalid
				owner(t, remote, "")
			}
			*field = old
		}
	})
	t.Run("ready peer view may omit private key hash", func(t *testing.T) {
		view := make([]*nodeMember, 0, len(nodes))
		for _, member := range nodes {
			clone := *member
			clone.KeyHash = ""
			view = append(view, &clone)
		}
		s.membership, s.membershipView = nil, &nodeMembershipView{Nodes: view}
		defer func() { s.membership, s.membershipView = &nodeMembershipState{Nodes: nodes}, nil }()
		owner(t, remote, "n1")
	})
	t.Run("historical member credential", func(t *testing.T) {
		alias := add("executor-88", remote, nodeStateReady, "executor-88", "fp88")
		defer delete(nodes, alias.NodeID)
		alias.KeyHash = hashNodeSecret("historical-node-fixture")
		owner(t, remote, "n1")
		namedCoordinator(t, s)
		request := httptest.NewRequest(http.MethodPost, memberQueuePrefix+"node-88/result", strings.NewReader("{}"))
		request.Header.Set("Authorization", "Bearer historical-node-fixture")
		response := httptest.NewRecorder()
		s.memberExecutorQueue(response, request)
		if response.Code != http.StatusForbidden {
			t.Fatalf("historical credential reached the result handler: HTTP %d", response.Code)
		}
	})
}
