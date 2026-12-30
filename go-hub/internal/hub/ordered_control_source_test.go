package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRecordedNetworkSource(t *testing.T) {
	for name, c := range map[string]struct {
		state     authSnapshotState
		pin, want string
	}{
		"no rights yet":                              {authSnapshotState{WriterID: "a"}, "p", ""},
		"the id is recorded":                         {authSnapshotState{Generation: 5, WriterID: "b", ControlSource: "a"}, "p", "a"},
		"1278 reader holds the announced id":         {authSnapshotState{Generation: 5, WriterID: "a", ReadOnly: true}, "", "a"},
		"1278 first coordinator, its own id":         {authSnapshotState{Generation: 5, WriterID: "a"}, "", "a"},
		"1278 successor with the installation's pin": {authSnapshotState{Generation: 5, WriterID: "b"}, "a", "a"},
	} {
		if got := recordedNetworkSource(c.state, c.pin); got != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}

func TestNewestRights(t *testing.T) {
	local := orderedObservation{Node: "a", Generation: 5, Digest: "x"}
	at := func(node string, generation uint64, digest string) orderedObservation {
		return orderedObservation{Node: node, Generation: generation, Digest: digest}
	}
	for name, c := range map[string]struct {
		peers       []orderedObservation
		replaceable bool
		want        string
	}{
		"nobody answered":                            {nil, true, ""},
		"peers are behind or equal":                  {[]orderedObservation{at("b", 4, "y"), at("c", 5, "x")}, true, ""},
		"the newest of two":                          {[]orderedObservation{at("b", 6, "y"), at("c", 7, "z")}, false, "c"},
		"same number, other rights, own are doubted": {[]orderedObservation{at("b", 5, "y")}, true, "b"},
		"same number, other rights, received ones":   {[]orderedObservation{at("b", 5, "y")}, false, ""},
		"newer beats an equal number":                {[]orderedObservation{at("b", 5, "y"), at("c", 6, "z")}, true, "c"},
		"an empty answer is no rights":               {[]orderedObservation{{Generation: 9}}, true, ""},
	} {
		got, found := newestRights(local, c.peers, c.replaceable)
		if found != (c.want != "") || found && got.Node != c.want {
			t.Errorf("%s: got %q, want %q", name, got.Node, c.want)
		}
	}
}

func TestSuccessorNumbersItsFirstChangeApart(t *testing.T) {
	writer, _, _, _ := bearerAdmissionNodes(t)
	orderedMemberFixtureView(t, writer, "member-mesh")
	// Another node took over from the same rights a minute ago. It jumped too,
	// and only a plain member has seen its changes.
	now := time.Now()
	writer.cfg.Now = func() time.Time { return now.Add(-time.Minute) }
	writer.authState.TakenOver = true
	former := writer.ownGenerationLocked(writer.authState.Generation + 1)
	writer.authState.TakenOver = false
	writer.cfg.Now = func() time.Time { return now }
	source, received := writer.authState.WriterID, writer.authState.Generation
	writer.authLocalID, writer.authState.ReadOnly = "successor", true
	if err := writer.reconcileOrderedAuthority(); err != nil {
		t.Fatal(err)
	}
	if writer.authState.Generation != received || !writer.authState.TakenOver {
		t.Fatal("taking over alone must not make members fetch anything")
	}
	first := uint64(now.Unix())
	if first < former+30 || former < received+orderedTakeoverStep {
		t.Fatalf("the former coordinator numbered its change %d, this one %d", former, first)
	}
	for i, want := range []uint64{first, first + 1} {
		if got := membershipHTTP(writer, "POST", "/admin/api/auth-snapshot/export", "fixture-owner", nil); got.Code != 200 {
			t.Fatal(got.Code, got.Body.String())
		}
		if writer.authState.Generation != want || writer.memberControlSourceID(writer.authLocalID) != source {
			t.Fatalf("change %d: generation %d under %q, want %d under %q", i+1, writer.authState.Generation, writer.memberControlSourceID(writer.authLocalID), want, source)
		}
	}
}

// Three voters: this node is c. The rights under a new id count only when the
// elected coordinator itself states them over the signed mesh.
func TestVoterFollowsOnlyTheElectedCoordinator(t *testing.T) {
	bundle := authSnapshot{Version: 1, WriterID: "new-id", Generation: 9, Tokens: &managedMCPTokenState{}, Clients: &oauthClientsState{}}
	stated := orderedObservation{Node: "b", Writer: "b", Generation: 9, Digest: authSnapshotDigest(bundle), Writable: true}
	other := stated
	other.Digest = "other"
	older := stated
	older.Generation = 8
	reader := stated
	reader.Writable = false
	for name, c := range map[string]struct {
		held orderedObservation
		want bool
	}{
		"the coordinator holds them":     {stated, true},
		"the coordinator holds others":   {other, false},
		"the coordinator is not there":   {older, false},
		"the peer does not lead":         {reader, false},
		"the coordinator does not reply": {orderedObservation{}, false},
	} {
		mesh := &ingressMesh{coordinator: "b", roster: ingressRoster, observations: map[string]orderedObservation{}}
		if c.held.Node != "" {
			mesh.observations["b"] = c.held
		}
		s := ingressServer(t, mesh, "c", 7)
		s.nodeIdentity = &nodeIdentity{WriterID: "old-id"}
		s.adoptRecordedSource()
		network := s.networkSource()
		if got := s.takesControlSource(context.Background(), bundle, orderedObservation{}); got != c.want {
			t.Errorf("%s: taken=%t", name, got)
		}
		follows := s.authSource() == "new-id" && s.nodeIdentity.WriterID == "new-id"
		if follows != c.want {
			t.Errorf("%s: follows=%t", name, follows)
		}
		if s.networkSource() != network {
			t.Errorf("%s: a coordinator that does not state the network's id changed it to %q", name, s.networkSource())
		}
	}
}

// A plain client has no mesh to ask: its enrolled source stays the only one.
func TestClientRefusesForeignServer(t *testing.T) {
	_, member, _, _ := bearerAdmissionNodes(t)
	before := member.authState
	bundle, err := member.readAuthSlot(before)
	if err != nil {
		t.Fatal(err)
	}
	bundle.WriterID, bundle.Generation = "foreign", before.Generation+1
	snapshot := controlSnapshot{Revision: bundle.Generation, Generation: bundle.Generation, Bundle: bundle}
	snapshot.SHA256 = controlSnapshotChecksum(snapshot)
	member.applyControlSnapshot(context.Background(), snapshot, "https://foreign.example", orderedObservation{})
	if member.authState != before {
		t.Fatalf("a foreign server replaced the rights: %+v", member.authState)
	}
}

// c led, went away and comes back to the role. Meanwhile b wrote newer rights.
func TestReturningCoordinatorCatchesUpBeforeItLeads(t *testing.T) {
	holder, _, _, _ := bearerAdmissionNodes(t)
	holder.cfg.AuthSnapshotBudget = authSnapshotMaxBudget
	holder.mu.Lock()
	for i := range 3000 {
		id := "filler-" + strings.Repeat("0", i%7) + time.Duration(i).String()
		holder.managedMCP[id] = managedMCPToken{ID: id, ClientID: "filler", TokenKind: "client", TokenDigest: sha256Hex([]byte(id)),
			BootstrapLabel: strings.Repeat("s", 200), IssuedAt: time.Now().Unix()}
	}
	err := holder.saveManagedMCPStateLocked()
	holder.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	mesh := &ingressMesh{coordinator: "c", roster: ingressRoster, observations: map[string]orderedObservation{}}
	holder.ordered = ingressServer(t, mesh, "b", 1).ordered
	snapshot, ok := holder.heldRights()
	if !ok || len(orderedJSON(snapshot)) <= orderedRightsPart {
		t.Fatalf("the fixture must need several parts: ok=%t size=%d", ok, len(orderedJSON(snapshot)))
	}
	newer := orderedObservation{Node: "b", Writer: "c", Generation: snapshot.Generation, Digest: holder.authState.Digest, Receipts: holder.authState.ClientAccessDigest}
	mesh.observations["b"] = newer
	var parts, votes atomic.Int32
	mesh.answer = func(peer string, body json.RawMessage) []byte {
		var ask struct {
			Rights *orderedRightsRequest `json:"ordered-rights-v1"`
			Write  *orderedWriteVote     `json:"ordered-write-v1"`
		}
		if json.Unmarshal(body, &ask) != nil {
			return nil
		}
		if ask.Rights != nil {
			parts.Add(1)
			var out bytes.Buffer
			holder.answerOrderedRights(&out, "c", *ask.Rights)
			return out.Bytes()
		}
		if ask.Write == nil || ask.Write.Authority.Generation < newer.Generation {
			return []byte("false")
		}
		votes.Add(1)
		return orderedJSON(orderedWriteAck{Node: peer, Vote: *ask.Write})
	}

	returned := membershipWriterNode(t, "returned")
	returned.cfg.AuthSnapshotBudget = authSnapshotMaxBudget
	returned.ordered = ingressServer(t, mesh, "c", 1).ordered
	returned.ordered.admission = returned.admissionState.Load
	returned.rightsUnconfirmed.Store(true)
	if returned.effectiveAuthMode() != "reader" {
		t.Fatal("a returning coordinator must not write by its old rights")
	}
	for i := 0; i < 5 && returned.rightsUnconfirmed.Load(); i++ {
		if err := returned.reconcileOrderedAuthority(); err != nil {
			t.Log(err)
		}
	}
	if returned.effectiveAuthMode() != "writer" || returned.authState.Generation != newer.Generation || parts.Load() < 2 || votes.Load() < 1 {
		t.Fatalf("mode %s, generation %d of %d, %d parts, %d votes", returned.effectiveAuthMode(), returned.authState.Generation, newer.Generation, parts.Load(), votes.Load())
	}
	if got, want := returned.memberControlSourceID(returned.authLocalID), snapshot.Bundle.WriterID; got != want {
		t.Fatalf("the network is announced as %q, want %q", got, want)
	}
}

// A cut-off coordinator keeps the role in its own view. Others lead meanwhile,
// so it may not go on by its old rights, neither while it is alone nor after.
func TestCutOffCoordinatorConfirmsItsRightsAgain(t *testing.T) {
	const slow, refuse, slowA = 1, 2, 3
	dead := func(ids ...string) func(*testing.T, *ingressMesh, *Server) {
		return func(_ *testing.T, m *ingressMesh, _ *Server) {
			m.mu.Lock()
			defer m.mu.Unlock()
			m.dead = map[string]bool{}
			for _, id := range ids {
				m.dead[id] = true
			}
		}
	}
	unconfirmed := func(t *testing.T, _ *ingressMesh, s *Server) {
		if s.ordered.writable() == nil {
			t.Error("a write without a majority was confirmed")
		}
	}
	// Member a agrees after b has refused, so the vote itself succeeds.
	refusedBy := func(generation uint64, digest string) func(*testing.T, *ingressMesh, *Server) {
		return func(t *testing.T, m *ingressMesh, s *Server) {
			m.mu.Lock()
			same := orderedObservation{Writer: "c", Generation: 7, Digest: "digest", Receipts: "receipts"}
			a, b := same, same
			a.Node, b.Node, b.Generation, b.Digest = "a", "b", generation, digest
			m.observations = map[string]orderedObservation{"a": a, "b": b}
			m.mu.Unlock()
			if err := s.ordered.writable(); err != nil {
				t.Error("a majority must be enough", err)
			}
			if err := s.reconcileOrderedAuthority(); err != nil && generation == 7 {
				t.Error(err)
			}
		}
	}
	for name, c := range map[string]struct {
		answer  int32
		happens func(*testing.T, *ingressMesh, *Server)
		doubt   bool
	}{
		"one member is down":                 {0, dead("a"), false},
		"no majority in sight":               {0, dead("a", "b"), true},
		"members refuse":                     {refuse, unconfirmed, true},
		"members do not answer":              {slow, unconfirmed, false},
		"one member knows newer rights":      {slowA, refusedBy(9, "digest"), true},
		"one member refuses without a cause": {slowA, refusedBy(7, "other"), false},
		"another member writes": {0, func(_ *testing.T, _ *ingressMesh, s *Server) {
			s.witnessOrderedWrite("b", orderedWriteVote{Writer: "b", Challenge: "x"})
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			var answer atomic.Int32
			mesh := &ingressMesh{coordinator: "c", roster: ingressRoster, answer: func(peer string, body json.RawMessage) []byte {
				switch answer.Load() {
				case slow:
					time.Sleep(orderedIngressBudget)
				case slowA:
					if peer == "a" {
						time.Sleep(200 * time.Millisecond)
					}
					return nil
				}
				return []byte("false")
			}}
			s := ingressServer(t, mesh, "c", 7)
			s.ordered.admission = s.admissionState.Load
			answer.Store(c.answer)
			c.happens(t, mesh, s)
			// Nobody confirms anything now, so a doubt stays visible.
			answer.Store(refuse)
			_ = s.reconcileOrderedAuthority()
			if doubt := s.effectiveAuthMode() != "writer"; doubt != c.doubt {
				t.Fatalf("reads again = %t, want %t", doubt, c.doubt)
			}
		})
	}
}

func TestLongRefusalShowsOnTheClientCard(t *testing.T) {
	start := time.Unix(1_800_000_000, 0)
	beats := func(m *memberTroubles, minutes int, mark func(int) uint64) time.Time {
		at := start
		for i := range minutes + 1 {
			at = start.Add(time.Duration(i) * time.Minute)
			m.note("shell:m", troubleRights, "why", mark(i), at)
		}
		return at
	}
	same := func(int) uint64 { return 5 }
	for name, c := range map[string]struct {
		minutes int
		mark    func(int) uint64
		after   time.Duration
		cleared bool
		want    string
	}{
		"nine minutes":                {9, same, 0, false, ""},
		"twelve minutes":              {12, same, 0, false, "for 12 min: why"},
		"it moves on, only slowly":    {12, func(i int) uint64 { return uint64(i / 6) }, 0, false, ""},
		"silent since: simply away":   {12, same, 3 * time.Minute, false, ""},
		"the client has taken rights": {12, same, 0, true, ""},
	} {
		var m memberTroubles
		at := beats(&m, c.minutes, c.mark)
		if c.cleared {
			m.clear("shell:m", troubleRights)
		}
		if got := m.text("shell:m", at.Add(c.after)); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	card := machineCardFromRow(map[string]any{"server_id": "shell:m", "name": "m", "status": "online",
		"meta": map[string]any{"connection_problem": "for 12 min: why"}}, "", true)
	if card["problem"] != "for 12 min: why" {
		t.Fatalf("the card hides the problem: %v", card)
	}
}

func TestClientDoesNotBackOffFromAnEntryWithoutCoordinator(t *testing.T) {
	status := http.StatusServiceUnavailable
	entry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
	defer entry.Close()
	for _, tc := range []struct {
		name           string
		status         int
		previous, want time.Duration
	}{
		{"no coordinator yet", http.StatusServiceUnavailable, 20 * time.Second, nodeConnDialBackoffMin},
		{"refused", http.StatusForbidden, 20 * time.Second, 40 * time.Second},
		{"refused for long", http.StatusForbidden, 50 * time.Second, nodeConnDialBackoffMax},
	} {
		status = tc.status
		_, err := dialNodeConn(context.Background(), entry.URL, "key", entry.Client())
		if err == nil {
			t.Fatalf("%s: the dial must fail", tc.name)
		}
		if got := nodeConnRetryAfter(tc.previous, err); got != tc.want {
			t.Errorf("%s: retry after %s, want %s", tc.name, got, tc.want)
		}
	}
}
