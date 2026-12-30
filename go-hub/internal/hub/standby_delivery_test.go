package hub

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func deliveryRoster(t *testing.T, writer, member *Server) *ingressMesh {
	t.Helper()
	now := time.Now().Unix()
	r := verifiedRoster{Domain: "fixture", Serial: 1, Issued: now - 1, Expires: now + 600, MaxStaleness: 600, members: map[string]bool{"writer-node": true}, nodes: map[string]rosterNode{"writer-node": {ID: "writer-node", Roles: []string{"candidate"}}, "member-a": {ID: "member-a", Roles: []string{"standby"}}}, Nodes: []json.RawMessage{json.RawMessage(`{"node_id":"member-a","roles":["standby"]}`)}}
	writer.membership.Nodes[member.nodeIdentity.NodeID].OrderedNodeID = "member-a"
	mesh := &ingressMesh{coordinator: "writer-node", roster: []string{"writer-node", "member-a"}}
	for id, s := range map[string]*Server{"writer-node": writer, "member-a": member} {
		s.ordered = ingressServer(t, mesh, id, 1).ordered
		s.ordered.OrderedLwwStore = newExchangeNode(t, id).store
		s.ordered.signedRoster = func() (verifiedRoster, error) { return r, nil }
	}
	return mesh
}

func TestStandbyDelivery(t *testing.T) {
	writer, member, _, key := signedConnectionNodes(t)
	_, token, err := writer.issueManagedMCPToken("fixture-oauth", 0, "https://member.example", "https://member.example/mcp")
	if err != nil || token.TokenDigest == "" {
		t.Fatal("missing test credential", err)
	}
	member.membershipMemberTick(http.DefaultClient, true)
	if len(member.managedMCP) == 0 {
		t.Fatal("missing old full copy")
	}
	mesh := deliveryRoster(t, writer, member)
	var prompts atomic.Int32
	var online atomic.Bool
	writer.membershipStop = make(chan struct{})
	defer writer.stopMembershipLoops()
	mesh.answer = func(peer string, body json.RawMessage) []byte {
		if peer == "member-a" && string(body) == `"pull-connection-rights-v1"` {
			prompts.Add(1)
			if online.Load() {
				return orderedJSON(member.requestStandbyPull("writer-node"))
			}
			return []byte("true")
		}
		return nil
	}
	w := membershipHTTP(writer, "DELETE", "/admin/api/clients/fixture-oauth", "fixture-owner", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), standbyWarning) {
		t.Fatalf("offline: %d %s", w.Code, w.Body.String())
	}
	until := time.Now().Add(5 * time.Second)
	for prompts.Load() == 0 && time.Now().Before(until) {
		time.Sleep(10 * time.Millisecond)
	}
	if prompts.Load() == 0 {
		t.Fatalf("no prompt: %v", writer.connectionRightsHealth())
	}
	got := membershipHTTP(writer, "GET", connectionRightsPath, key, nil)
	if got.Code != 200 || writer.standbyNotice() == "" {
		t.Fatalf("delivery without disk: %d", got.Code)
	}
	online.Store(true)
	until = time.Now().Add(6 * time.Second)
	for writer.standbyNotice() != "" && time.Now().Before(until) {
		time.Sleep(20 * time.Millisecond)
	}
	raw, err := os.ReadFile(member.connectionRightsFile())
	if err != nil || !strings.Contains(string(raw), `"allowed_tools"`) || strings.Contains(string(raw), writer.cfg.OAuthClientSecret) || strings.Contains(string(raw), "token_digest") || len(member.connectionRights.revocations()) == 0 || writer.standbyNotice() != "" {
		t.Fatalf("delivery: %v %v %s", err, member.connectionRightsHealth(), writer.standbyNotice())
	}
	if err := filepath.WalkDir(member.cfg.ConfigDir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(path)
		if strings.Contains(string(data), token.TokenDigest) {
			t.Errorf("credential digest left in %s", entry.Name())
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	writer.mu.Lock()
	err = writer.takeOverRightsLocked()
	writer.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if writer.standbyNotice() == "" {
		t.Fatal("new writer inherited confirmation")
	}
	var offered connectionRightsBundle
	if json.Unmarshal(got.Body.Bytes(), &offered) != nil || offered.Revision == "" {
		t.Fatal("no revision")
	}
	writer.offerStandby("member-a", "")
	writer.mu.Lock()
	writer.accessProfiles["extra"] = AccessProfile{ID: "extra"}
	writer.mu.Unlock()
	if next := writer.offerStandby("member-a", offered.Revision); next.Revision == offered.Revision || writer.standbyNotice() != "" {
		t.Fatal("unrelated revision starved confirmation")
	}
}

func TestStandbyWriteFailureDoesNotConfirm(t *testing.T) {
	writer, member, _, key := signedConnectionNodes(t)
	revokeFixtureConnection(t, writer)
	writer.updateConnectionRights()
	deliveryRoster(t, writer, member)
	path := member.connectionRightsFile()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	member.pullStandby()
	old, _ := member.connectionRights.current()
	got := membershipHTTP(writer, "GET", connectionRightsPath+"?known="+url.QueryEscape(old.Revision), key, nil)
	if got.Code != 200 || writer.standbyNotice() == "" {
		t.Fatal("failed save acknowledged")
	}
}

func TestOrdinaryRevokeHasNoStandbyFields(t *testing.T) {
	writer, _, _, _ := signedConnectionNodes(t)
	got := membershipHTTP(writer, "DELETE", "/admin/api/clients/fixture-oauth", "fixture-owner", nil)
	if got.Code != 200 || strings.Contains(got.Body.String(), "standby") {
		t.Fatalf("ordinary reply: %d %s", got.Code, got.Body.String())
	}
}

func TestStandbyCannotDownloadFullSnapshot(t *testing.T) {
	writer, member, _, key := signedConnectionNodes(t)
	deliveryRoster(t, writer, member)
	got := membershipHTTP(writer, http.MethodGet, "/admin/api/nodes/control-snapshot", key, nil)
	if got.Code != 403 {
		t.Fatalf("snapshot status %d", got.Code)
	}
	writer.membership.Nodes[member.nodeIdentity.NodeID].OrderedNodeID = "absent"
	if got := membershipHTTP(writer, http.MethodGet, connectionRightsPath, key, nil); got.Code != 403 {
		t.Fatalf("unlisted member: %d", got.Code)
	}
}
