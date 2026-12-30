package hub

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/megamen32/gptadmin/go-shellmcp/connectionrights"
)

type deviceKey struct{ id, public, fingerprint string }

func newDeviceKey(id string, seed byte) deviceKey {
	secret := make([]byte, ed25519.SeedSize)
	secret[0] = seed
	public := ed25519.NewKeyFromSeed(secret).Public().(ed25519.PublicKey)
	sum := sha256.Sum256(public)
	return deviceKey{id, base64.RawURLEncoding.EncodeToString(public), "SHA256:" + base64.RawURLEncoding.EncodeToString(sum[:])}
}

func (k deviceKey) machine(name string) connectionrights.Machine {
	return connectionrights.Machine{Name: name, ServerID: k.id, PublicKey: k.public, Fingerprint: k.fingerprint, ShellTokenHash: shellTokenHash("shell-secret")}
}

// poll is one queue poll of an executor that holds the shared shell token.
func poll(t *testing.T, s *Server, name string, key deviceKey) string {
	t.Helper()
	q := url.Values{"timeout": {"0"}, "connection_rights": {"1"}}
	if key.id != "" {
		q.Set("server_id", key.id)
		q.Set("public_key", key.public)
		q.Set("fingerprint", key.fingerprint)
	}
	r := httptest.NewRequest(http.MethodGet, "/queue/"+name+"?"+q.Encode(), nil)
	r.Header.Set("Authorization", "Bearer shell-secret")
	s.Handler().ServeHTTP(httptest.NewRecorder(), r)
	s.mu.Lock()
	defer s.mu.Unlock()
	if a := s.agents["shell:"+name]; a != nil {
		return a.Status
	}
	return ""
}

// withMachines gives the node the decisions of home with a signed machine list.
func withMachines(t *testing.T, s *Server, machines ...connectionrights.Machine) {
	t.Helper()
	signer, _ := connectionrights.SigningKey("home-secret")
	list, err := connectionrights.SignMachines(signer, machines)
	if err != nil {
		t.Fatal(err)
	}
	bundle, records := s.connectionRights.current()
	public := signer.Public().(ed25519.PublicKey)
	bundle.Key, bundle.Machines = connectionrights.EncodeKey(public), &list
	s.connectionRights.install(bundle, public, records, s.now())
}

func TestStandbyApprovesOnlyMachinesHomeSigned(t *testing.T) {
	s, _, _ := spareNode(t)
	outside, intruder := newDeviceKey("id-a", 1), newDeviceKey("id-x", 2)
	withMachines(t, s, outside.machine("outside-a"))

	// The shared token and the name of an approved machine are not enough.
	if got := poll(t, s, "outside-a", intruder); got == "online" {
		t.Fatal("another device under an approved name is online")
	}
	if got := poll(t, s, "outside-a", deviceKey{}); got == "online" {
		t.Fatal("an approved name without a device key is online")
	}
	if got := poll(t, s, "outside-a", outside); got != "online" {
		t.Fatalf("the machine home approved is %q", got)
	}
	if got := poll(t, s, "stranger", intruder); got == "online" {
		t.Fatal("a machine home never approved is online")
	}
	r, err := standbyRequest(t, s, standbyToken)
	if err != nil {
		t.Fatal(err)
	}
	reply := s.callShellToolWithReceiptTargetForRequest(r, "shell:stranger", "", "shell_exec", map[string]any{"cmd": "true"}, true, time.Second, "", "", nil, nil)
	if reply["task_id"] != nil || reply["job_id"] != nil {
		t.Fatalf("a command was queued for a machine home never approved: %v", reply)
	}
	// A list signed by another key approves nothing.
	other, _ := connectionrights.SigningKey("other-secret")
	forged, _ := connectionrights.SignMachines(other, []connectionrights.Machine{intruder.machine("forged")})
	bundle, records := s.connectionRights.current()
	bundle.Machines = &forged
	s.connectionRights.install(bundle, s.connectionRights.key, records, s.now())
	if got := poll(t, s, "forged", intruder); got == "online" {
		t.Fatal("a list signed by another key approved a machine")
	}
}

func TestMachineListChangesNothingWithoutStandbyRole(t *testing.T) {
	s := New(Config{PollMaxTimeout: 1, DefaultTimeout: 1, ShellToken: "shell-secret"})
	outside := newDeviceKey("id-a", 1)
	withMachines(t, s, outside.machine("outside-a"))
	if got := poll(t, s, "outside-a", outside); got != "awaiting_approval" {
		t.Fatalf("a node without the standby role took approval from the list: %q", got)
	}
}

func TestStandbyClientDigests(t *testing.T) {
	home := New(Config{OAuthClientSecret: "home-secret", ShellToken: "shared-fixture-key"})
	s, public, _ := spareNode(t)
	home.connectionRights.install(connectionRightsBundle{Schema: 1, Key: connectionrights.EncodeKey(public)}, public, nil, home.now())
	for name, key := range map[string]deviceKey{"bound": outsideKey, "shared": leafKey} {
		meta := map[string]any{"approved": true, "server_id": key.id, "public_key": key.public, "fingerprint": key.fingerprint}
		if name == "bound" {
			meta[shellTokenHashMetaKey] = shellTokenHash("individual-fixture-key")
		}
		home.agents["shell:"+name] = &Agent{AgentID: "shell:" + name, Kind: "virtual_shell", Status: "online", Meta: meta}
	}
	bundle := home.offerStandby("spare", "")
	if err := s.acceptConnectionRights(bundle, true); err != nil {
		t.Fatal(err)
	}
	raw, err := readConnectionRights(s.connectionRightsFile())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("fixture-key")) || s.cfg.ShellToken != "" {
		t.Fatal("standby received a raw credential")
	}
	for _, tc := range []struct {
		name, token string
		status      int
	}{{"bound", "individual-fixture-key", 200}, {"shared", "shared-fixture-key", 200}, {"bound", "shared-fixture-key", 401}, {"shared", "individual-fixture-key", 401}, {"unknown", "shared-fixture-key", 401}} {
		r := httptest.NewRequest("GET", "/queue/"+tc.name+"/durable-capability", nil)
		r.Header.Set("Authorization", "Bearer "+tc.token)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Errorf("%s: got %d want %d", tc.name, w.Code, tc.status)
		}
	}
}

func TestHomeSignsApprovedMachinesForStandby(t *testing.T) {
	s := New(Config{PollMaxTimeout: 1, DefaultTimeout: 1, OAuthClientSecret: "home-secret", ShellToken: "shell-secret"})
	signer, _ := connectionrights.SigningKey("home-secret")
	public := signer.Public().(ed25519.PublicKey)
	s.connectionRights.install(connectionRightsBundle{Schema: 1, Key: connectionrights.EncodeKey(public)}, public, nil, s.now())
	outside, pending := newDeviceKey("id-a", 1), newDeviceKey("id-p", 2)
	s.mu.Lock()
	s.agents["shell:outside-a"] = &Agent{AgentID: "shell:outside-a", Kind: "virtual_shell", Status: "online",
		Meta: map[string]any{"approved": true, "server_id": outside.id, "public_key": outside.public, "fingerprint": outside.fingerprint}}
	s.agents["shell:pending"] = &Agent{AgentID: "shell:pending", Kind: "virtual_shell", Status: "awaiting_approval",
		Meta: map[string]any{"approved": false, "server_id": pending.id, "public_key": pending.public, "fingerprint": pending.fingerprint}}
	s.agents["shell:no-key"] = &Agent{AgentID: "shell:no-key", Kind: "virtual_shell", Status: "online", Meta: map[string]any{"approved": true}}
	s.agents["shell:off"] = &Agent{AgentID: "shell:off", Kind: "virtual_shell", Status: "disabled",
		Meta: map[string]any{"approved": true, "server_id": pending.id, "public_key": pending.public, "fingerprint": pending.fingerprint}}
	s.mu.Unlock()
	bundle := s.offerStandby("spare", "")
	if bundle.Machines == nil || connectionrights.VerifyMachines(public, *bundle.Machines) != nil {
		t.Fatalf("home offers no valid signed machine list: %+v", bundle.Machines)
	}
	raw, _ := json.Marshal(bundle.Machines.Machines)
	if want, _ := json.Marshal([]connectionrights.Machine{outside.machine("outside-a")}); !bytes.Equal(raw, want) {
		t.Fatalf("home signed %s, want only the approved machine with its key", raw)
	}
	if again := s.offerStandby("spare", bundle.Revision); again.Revision != bundle.Revision {
		t.Fatal("the same approvals change the revision, so the standby downloads everything again")
	}
}

func TestStandbyRefusesHomeMachineCallAtOnce(t *testing.T) {
	s, _, _ := spareNode(t)
	for _, target := range []string{"shell:home-a", "shell:never-seen"} {
		body := strings.NewReader(`{"target":"` + target + `","tool":"shell_exec","arguments":{"argv":["true"]}}`)
		r := httptest.NewRequest(http.MethodPost, "/mcp-relay/call", body)
		r.Header.Set("Authorization", "Bearer "+standbyToken)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		started := time.Now()
		s.Handler().ServeHTTP(w, r)
		if !strings.Contains(w.Body.String(), standbyRefusalCode) || w.Code == http.StatusOK || time.Since(started) > 2*time.Second {
			t.Errorf("%s: %d %s", target, w.Code, w.Body.String())
		}
	}
}

// The standby node polls its own hub, as every node does. Its generated
// SHELL_TOKEN must neither stop the start nor open a queue.
func TestStandbyServesItsOwnExecutor(t *testing.T) {
	s, _, _ := spareNode(t)
	s.cfg.ShellToken = "generated-at-install"
	local := strings.Repeat("l", 64)
	identity := map[string]string{"server_id": "id-spare", "public_key": "public", "fingerprint": "print"}
	if err := s.RegisterLocalExecutor("spare", identity, local); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		method, path, body, token string
		want                      bool
	}{
		{"GET", "/queue/spare", "", local, true},
		{"POST", "/heartbeat", `{"name":"spare"}`, local, true},
		{"GET", "/queue/spare", "", s.cfg.ShellToken, false},
		{"GET", "/queue/outside-a", "", local, false},
		{"GET", "/queue/outside-a", "", s.cfg.ShellToken, false},
	} {
		passed := false
		r := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
		r.Header.Set("Authorization", "Bearer "+c.token)
		s.requireShell(func(http.ResponseWriter, *http.Request) { passed = true })(httptest.NewRecorder(), r)
		if passed != c.want {
			t.Errorf("%s %s with %.9s: passed=%v", c.method, c.path, c.token, passed)
		}
	}
}
