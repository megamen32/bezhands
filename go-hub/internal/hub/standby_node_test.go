package hub

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/megamen32/gptadmin/go-shellmcp/connectionrights"
)

// The device keys of the machines home approved in spareNode.
var outsideKey, leafKey = newDeviceKey("id-outside-a", 1), newDeviceKey("id-old-leaf", 3)

const (
	standbyToken = "gptk_outside_secret-value-that-home-knows"
	revokedToken = "gptk_revoked_secret-value-that-home-revoked"
)

func tokenDigest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// spareNode is a standby whose signed list expired three days ago: home and
// every candidate are gone. Its decisions were signed at home for a week.
func spareNode(t *testing.T) (*Server, ed25519.PublicKey, *time.Time) {
	t.Helper()
	signer, err := connectionrights.SigningKey("home-secret")
	if err != nil {
		t.Fatal(err)
	}
	signedAt := time.Now()
	clock := signedAt.Add(time.Hour)
	outside := connectionrights.SubjectOf(connectionrights.KindToken, "outside")
	revoked := connectionrights.SubjectOf(connectionrights.KindToken, "revoked")
	week := connectionRightsClock{generation: 1, now: signedAt, ttl: 168 * time.Hour}
	grants := map[connectionrights.Subject]connectionGrant{
		outside: {machines: []string{"outside-a", "home-a"}, digests: []string{tokenDigest(standbyToken)}},
		revoked: {machines: []string{"outside-a"}, digests: []string{tokenDigest(revokedToken)}},
	}
	records, err := signConnectionGrants(signer, nil, grants, week)
	if err != nil {
		t.Fatal(err)
	}
	delete(grants, revoked)
	week.now = signedAt.Add(time.Minute)
	if records, err = signConnectionGrants(signer, records, grants, week); err != nil {
		t.Fatal(err)
	}
	s := New(Config{PollMaxTimeout: 1, DefaultTimeout: 1, ConfigDir: t.TempDir(), PublicOrigin: "https://hub.example", MCPResource: "https://hub.example", Now: func() time.Time { return clock }})
	public := signer.Public().(ed25519.PublicKey)
	// Home approved two machines outside home, each with its own device key.
	machines, err := connectionrights.SignMachines(signer, []connectionrights.Machine{outsideKey.machine("outside-a"), leafKey.machine("old-leaf")})
	if err != nil {
		t.Fatal(err)
	}
	s.connectionRights.install(connectionRightsBundle{Key: connectionrights.EncodeKey(public), Machines: &machines,
		Bindings: map[string]standbyBinding{"outside": {"limited", "gptadmin.read gptadmin.exec", "full"}},
		Profiles: map[string]AccessProfile{"limited": {ID: "limited", Version: 1, AccessMode: "full", ApprovalMode: "bounded_autonomous", AllowedTargets: []string{"shell:outside-a", "shell:home-a", "shell:never-seen"}, AllowedTools: []string{"shell_exec"}}}}, public, records, clock)
	threeDaysAgo := clock.Add(-72 * time.Hour).Unix()
	roster := verifiedRoster{Domain: "fixture", Serial: 7, Issued: threeDaysAgo - 86400, Expires: threeDaysAgo, MaxStaleness: 86400,
		members: map[string]bool{"home-node": true},
		nodes: map[string]rosterNode{"home-node": {ID: "home-node", Roles: []string{"candidate"}}, "spare": {ID: "spare", Roles: []string{standbyRole}},
			"entry": {ID: "entry", Roles: []string{"leaf"}}}}
	s.ordered = &orderedControl{id: "spare", OrderedLwwStore: newExchangeNode(t, "spare").store}
	s.ordered.signedRoster = func() (verifiedRoster, error) { return roster, nil }
	s.membership = &nodeMembershipState{Nodes: map[string]*nodeMember{}}
	s.membership.Nodes["home-node"] = &nodeMember{NodeID: "home-node", OrderedNodeID: "home-node", Name: "shell:home-a"}
	return s, public, &clock
}

func standbyRequest(t *testing.T, s *Server, token string) (*http.Request, error) {
	t.Helper()
	claims, err := s.verifyStandbyBearer(token)
	r := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	return s.withLaunchConnection(requestWithAuthClaims(r, claims), claims), err
}

func TestStandbyProfileAndJobIsolation(t *testing.T) {
	s, public, _ := spareNode(t)
	home := New(Config{OAuthClientSecret: "home-secret", PollMaxTimeout: 1, DefaultTimeout: 1, PublicOrigin: "https://hub.example", MCPResource: "https://hub.example/mcp"})
	b, records := s.connectionRights.current()
	p := b.Profiles["limited"]
	p.AllowedTools = []string{"system_inspect"}
	p.ReadRoots = &[]string{"/allowed"}
	home.accessProfiles[p.ID] = p
	home.managedMCP["outside"] = managedMCPToken{ID: "outside", ClientID: "outside", TokenKind: "durable", TokenDigest: tokenDigest(standbyToken), AccessMode: "full", Scope: "gptadmin.read gptadmin.exec", ProfileID: p.ID, Role: "client", Issuer: home.cfg.PublicOrigin, Audience: home.cfg.MCPResource, IssuedAt: home.now().Unix()}
	home.connectionRights.install(connectionRightsBundle{Key: b.Key}, public, records, s.now())
	offered := home.offerStandby("spare", "")
	offered.Machines = b.Machines
	s.connectionRights.install(offered, public, records, s.now())
	for _, hub := range []*Server{home, s} {
		r := httptest.NewRequest("POST", "/mcp-relay/call", strings.NewReader(`{"target":"shell:outside-a","tool":"shell_exec","arguments":{"argv":["true"]}}`))
		r.Header.Set("Authorization", "Bearer "+standbyToken)
		w := httptest.NewRecorder()
		hub.Handler().ServeHTTP(w, r)
		if w.Code != 403 || !strings.Contains(w.Body.String(), "access profile denies") {
			t.Fatalf("tool: %d %s", w.Code, w.Body.String())
		}
		hub.requireCtl(func(w http.ResponseWriter, r *http.Request) {
			acl, err := hub.toolFilesystemACL(r, "shell:outside-a", "system_inspect", map[string]any{"action": "read_file", "path": "/other/data"})
			if err != nil || acl == nil || acl.ReadRoots == nil || !slices.Equal(*acl.ReadRoots, []string{"/allowed"}) {
				t.Fatalf("executor did not receive the one permitted root: %v %v", acl, err)
			}
			for _, id := range []string{"own", "foreign"} {
				caller := taskCallerFromRequest(r)
				if id == "foreign" {
					caller.ConnectionID = "other"
					caller.TokenID = "other"
				}
				hub.shellJobs[id] = &shellJob{ID: id, Caller: caller, Status: "completed", Server: "outside-a"}
			}
		})(httptest.NewRecorder(), r)
		for id, want := range map[string]int{"own": 200, "foreign": 404} {
			req := httptest.NewRequest("GET", "/mcp-relay/job/"+id, nil)
			req.Header.Set("Authorization", "Bearer "+standbyToken)
			result := httptest.NewRecorder()
			hub.Handler().ServeHTTP(result, req)
			if result.Code != want {
				t.Errorf("%s: %d %s", id, result.Code, result.Body.String())
			}
		}
	}
	offered.Bindings = nil
	s.connectionRights.install(offered, public, records, s.now())
	if _, err := s.verifyStandbyBearer(standbyToken); err == nil {
		t.Fatal("missing profile binding accepted")
	}
}

func TestStandbyRejectsUnboundAndUnknown(t *testing.T) {
	s, _, _ := spareNode(t)
	b, records := s.connectionRights.current()
	b.Profiles = nil
	s.connectionRights.install(b, s.connectionRights.key, records, s.now())
	for path, token := range map[string]string{"/mcp-relay/call": standbyToken, "/queue/unknown?connection_rights=1&timeout=0": "unregistered-client-secret"} {
		method := "GET"
		if token == standbyToken {
			method = "POST"
		}
		r := httptest.NewRequest(method, path, strings.NewReader(`{"target":"shell:home-a","tool":"shell_exec","arguments":{"argv":["true"]}}`))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != 401 {
			t.Errorf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
}

func TestStandbyServesWhileHomeIsLost(t *testing.T) {
	s, home, clock := spareNode(t)
	if !s.localStandby() {
		t.Fatal("a standby with an expired signed list stops being one")
	}
	// An executor that is not authenticated cannot claim to check signed access.
	poll := httptest.NewRecorder()
	s.Handler().ServeHTTP(poll, httptest.NewRequest(http.MethodGet, "/queue/outside-a?connection_rights=1", nil))
	if _, marked := s.standbyVerifiers.Load("outside-a"); marked || poll.Code != http.StatusUnauthorized {
		t.Fatalf("an unauthenticated poll marked the machine: %d", poll.Code)
	}
	// The executor polled once with its credential and asked for signed access.
	poll = httptest.NewRecorder()
	authed := httptest.NewRequest(http.MethodGet, "/queue/outside-a?connection_rights=1&timeout=0&server_id="+outsideKey.id+
		"&public_key="+outsideKey.public+"&fingerprint="+url.QueryEscape(outsideKey.fingerprint), nil)
	authed.Header.Set("Authorization", "Bearer shell-secret")
	s.Handler().ServeHTTP(poll, authed)
	if _, marked := s.standbyVerifiers.Load("outside-a"); !marked {
		t.Fatalf("an authenticated poll was not counted: %d %s", poll.Code, poll.Body.String())
	}
	r, err := standbyRequest(t, s, standbyToken)
	if err != nil {
		t.Fatal("a committed token is refused:", err)
	}
	reply := s.callShellToolWithReceiptTargetForRequest(r, "shell:outside-a", "", "shell_exec", map[string]any{"cmd": "true"}, true, time.Second, "", "", nil, nil)
	id, _ := reply["task_id"].(string)
	if id == "" {
		id, _ = reply["job_id"].(string)
	}
	s.mu.Lock()
	job := s.shellJobs[id]
	s.mu.Unlock()
	if job == nil {
		t.Fatalf("an allowed command to an outside machine was not queued: %v", reply)
	}
	payload := map[string]any{}
	s.addConnectionRights(payload, job)
	record, err := connectionrights.Decode(payload[connectionrights.Field].(json.RawMessage))
	proof, _ := payload[connectionrights.ProofField].(string)
	// What the executor of PR 81 checks before it starts anything.
	if err != nil || connectionrights.Verify(home, record) != nil || !connectionrights.AllowsMachine(record, "outside-a") ||
		connectionrights.Expired(record, *clock) || !connectionrights.NeedsProof(record) || !connectionrights.Proves(record, proof) {
		t.Fatalf("the executor would refuse the offer: %v proof=%q", err, proof)
	}
	if payload[connectionrights.OfferField] != nil {
		t.Fatal("a node without the key signed an offer")
	}

	// The executor now polls home. Its completed receipt must still be readable here.
	s.mu.Lock()
	job.Status, job.ClientHistory, job.DoneAt = "completed", true, nowFloat()
	s.mu.Unlock()
	read := httptest.NewRequest(http.MethodGet, "/mcp-relay/job/"+id+"?detail=full", nil).WithContext(r.Context())
	read.Header = r.Header.Clone()
	result := httptest.NewRecorder()
	s.mcpRelayJob(result, read)
	var receipt map[string]any
	if result.Code != 200 || json.Unmarshal(result.Body.Bytes(), &receipt) != nil || receipt["status"] != "completed" {
		t.Fatalf("standby receipt: %d %s", result.Code, result.Body.String())
	}

	// old-leaf is approved at home but has never asked this node for signed access.
	s.mu.Lock()
	s.agents["shell:old-leaf"] = &Agent{AgentID: "shell:old-leaf", Kind: "virtual_shell", Status: "online",
		Meta: map[string]any{"server_id": leafKey.id, "public_key": leafKey.public, "fingerprint": leafKey.fingerprint}}
	s.mu.Unlock()
	for name, refusal := range map[string]string{"home-a": standbyHomeMachine, "silent-b": standbyUnapproved, "old-leaf": standbyUnverified} {
		got := s.callShellToolWithReceiptTargetForRequest(r, "shell:"+name, "", "shell_exec", map[string]any{"cmd": "true"}, true, time.Second, "", "", nil, nil)
		if got["code"] != standbyRefusalCode || got["error"] != refusal {
			t.Errorf("%s: %v", name, got)
		}
	}
	got := s.callShellToolWithReceiptTargetForRequest(r, "shell:outside-a", "", "shell_exec", map[string]any{"cmd": "echo <secret:x>"}, true, time.Second, "", "", []string{"value"}, nil)
	if got["error"] != standbySecretRefusal {
		t.Errorf("secret: %v", got)
	}
	if got := s.secretToolForRequest(r, "secret_request", nil).(map[string]any); got["code"] != standbyRefusalCode {
		t.Errorf("secret tool: %v", got)
	}
	for _, path := range []string{"/admin/api/clients", "/admin/api/clients/revoke-all", "/register", "/admin/api/secrets"} {
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader("{}")))
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), standbyRefusalCode) {
			t.Errorf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
	// Before its first poll an executor asks what this Hub supports, and later it
	// reports what it did. None of that names signed access.
	for method, path := range map[string]string{http.MethodGet: "/queue/outside-a/durable-capability", http.MethodPost: "/queue/outside-a/result"} {
		w, asked := httptest.NewRecorder(), httptest.NewRequest(method, path, strings.NewReader("{}"))
		asked.Header.Set("Authorization", "Bearer shell-secret")
		s.Handler().ServeHTTP(w, asked)
		if w.Code == http.StatusConflict || method == http.MethodGet && !strings.Contains(w.Body.String(), `"durable_accept":1`) {
			t.Errorf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
	old := httptest.NewRecorder()
	s.Handler().ServeHTTP(old, httptest.NewRequest(http.MethodGet, "/queue/old-c", nil))
	if old.Code != http.StatusConflict {
		t.Errorf("an executor that does not check signed access may poll: %d", old.Code)
	}

	if _, err := standbyRequest(t, s, revokedToken); err != errConnectionRevoked {
		t.Errorf("revoked: %v", err)
	}
	if _, err := standbyRequest(t, s, "header.payload.signature"); err != errStandbyHomeAccess {
		t.Errorf("home access: %v", err)
	}
	mcp := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	mcp.Header.Set("Authorization", "Bearer header.payload.signature")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, mcp)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("home access over HTTP: %d", w.Code)
	}
	*clock = clock.Add(8 * 24 * time.Hour)
	if _, err := standbyRequest(t, s, standbyToken); err != errStandbyExpired {
		t.Errorf("past the signed end: %v", err)
	}
	if standbyReady(s.connectionRights.records, *clock) {
		t.Error("a standby without valid decisions reports ready")
	}
}

func TestEntryPrefersCandidates(t *testing.T) {
	now := time.Now().Unix()
	r := verifiedRoster{Serial: 1, Issued: now - 10, Expires: now + 600, MaxStaleness: 600,
		members: map[string]bool{"b": true, "a": true},
		nodes: map[string]rosterNode{"a": {Roles: []string{"candidate"}}, "b": {Roles: []string{"candidate"}},
			"spare": {Roles: []string{standbyRole}}, "entry": {Roles: []string{"leaf"}}}}
	if got := entryNodes(r); !slices.Equal(got, []string{"a", "b", "spare"}) {
		t.Fatalf("the entry tries %v", got)
	}
	stale := r
	stale.Issued, stale.Expires = now-4*86400, now-3*86400
	for _, c := range []struct {
		roster     verifiedRoster
		self, peer string
		want       bool
	}{{r, "a", "entry", true}, {stale, "a", "entry", false}, {stale, "spare", "entry", true}, {stale, "spare", "b", false}, {r, "entry", "entry", false}} {
		if got := entryAdmits(c.roster, c.self, c.peer, now); got != c.want {
			t.Errorf("%s from %s, fresh %v: %v", c.self, c.peer, c.roster.fresh(now), got)
		}
	}
}

func TestStandbyRefusesToStart(t *testing.T) {
	entry := netip.MustParseAddr("192.0.2.10")
	spare := rosterNode{Roles: []string{standbyRole}}
	for name, err := range map[string]error{
		"shell":   standbyStartProblem("", "shell-secret", "", spare, nil, nil),
		"secret":  standbyStartProblem("s", "", "", spare, nil, nil),
		"leaf":    standbyStartProblem("", "", `{"listen":":443"}`, spare, nil, nil),
		"address": standbyStartProblem("", "", "", spare, []netip.Addr{netip.MustParseAddr("::ffff:192.0.2.10")}, []netip.Addr{entry}),
	} {
		if err == nil {
			t.Errorf("%s: started", name)
		}
	}
	if err := standbyStartProblem("", "", "", spare, []netip.Addr{netip.MustParseAddr("198.51.100.7")}, []netip.Addr{entry}); err != nil {
		t.Fatal(err)
	}
}

// A renewal may hold the list's lock for as long as a slow disk needs. Every
// request asks whether this node is a standby, so the question must not wait.
func TestRequestsDoNotWaitForTheSignedList(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	s := New(Config{ConfigDir: t.TempDir()})
	s.ordered = &orderedControl{id: "home-a", signedRoster: func() (verifiedRoster, error) {
		<-release
		return verifiedRoster{}, nil
	}}
	s.ordered.self.Store(&rosterNode{ID: "home-a", Roles: []string{"candidate"}})
	served := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		s.standbyGate(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })).
			ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/healthz", nil))
		served <- w.Code
	}()
	select {
	case code := <-served:
		if code != http.StatusNoContent {
			t.Fatalf("status = %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a request waits for the signed list")
	}
}

// The installer starts every member as a reader. A home reader answers 503
// until it holds a copy of access; a standby never holds one.
func TestStandbyDoesNotWaitForACopyOfAccess(t *testing.T) {
	s, _, _ := spareNode(t)
	s.cfg.AuthMode = "reader"
	call := httptest.NewRequest(http.MethodPost, "/mcp-relay/call", strings.NewReader(`{"target":"shell:home-a","tool":"shell_exec","arguments":{"cmd":"true"}}`))
	call.Header.Set("Authorization", "Bearer "+standbyToken)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, call)
	if w.Code == http.StatusServiceUnavailable || w.Code == http.StatusUnauthorized {
		t.Fatalf("a signed credential met the check of home readers: %d %s", w.Code, w.Body.String())
	}
}
