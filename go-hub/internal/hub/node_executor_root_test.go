package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// A writer of 1279 refuses a heartbeat whose executor_meta holds a key it does
// not know, and a rolling update has such a writer for a while.
func TestNodeHeartbeatFitsThePreviousWriter(t *testing.T) {
	var heartbeat map[string]any
	previous := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/heartbeat") {
			_ = json.NewDecoder(r.Body).Decode(&heartbeat)
		}
		http.Error(w, "stop here", http.StatusServiceUnavailable)
	}))
	defer previous.Close()
	member, _, _ := membershipMemberNode(t, "peer", previous.URL, "")
	member.membershipMu.Lock()
	member.membershipView = &nodeMembershipView{WriterID: "previous-writer", Nodes: []*nodeMember{
		{NodeID: "previous-writer", HubBuildVersion: 1279},
	}}
	member.membershipMu.Unlock()
	member.mu.Lock()
	member.agents["shell:peer"].Meta["file_transfer_version"] = float64(2)
	member.agents["shell:peer"].Meta[rootDoorMeta] = float64(1)
	member.agents["shell:peer"].Meta["self_repair_state"] = "ready"
	member.agents["shell:peer"].Meta["self_repair_problem"] = "fixture"
	member.agents["shell:peer"].Meta[updateCheckedAt] = "2026-01-01T00:00:00Z"
	member.mu.Unlock()
	member.membershipMemberTick(&http.Client{Timeout: 5 * time.Second}, true)

	known := []string{"build_version", "file_transfer_version", "file_stream_version", "filesystem_acl_version", "cores", "mem_mb", rootDoorMeta,
		"git_commit", "os", "hostname", "backend", "mode", "default_user", "default_home", "default_cwd",
		"physical_machine_id", rootRunsAsMeta, rootChildrenMeta}
	meta := mapValue(heartbeat["executor_meta"])
	if intFromAny(meta["file_transfer_version"]) != 2 || intFromAny(meta[rootDoorMeta]) != 1 {
		t.Fatalf("heartbeat lost the executor facts: %v", heartbeat)
	}
	for key := range meta {
		if !slices.Contains(known, key) {
			t.Fatalf("1279 refuses %q", key)
		}
	}
}

func TestMembershipMirrorsTheRootDoor(t *testing.T) {
	writer := membershipWriterNode(t, "writer")
	ws := httptest.NewServer(writer.Handler())
	defer ws.Close()
	writer.cfg.NodePublicURL = ws.URL
	writer.ensureWriterSelfEntry()
	member, nodeID, key := membershipMemberNode(t, "peer", ws.URL, "")
	ms := httptest.NewServer(member.Handler())
	defer ms.Close()
	grant := membershipIssueGrant(t, writer, "shell:peer")
	if joined := membershipJoin(t, writer, grant, nodeID, key, "shell:peer", ms.URL); joined["__status"] != 200 {
		t.Fatal(joined)
	}
	writer.mu.Lock()
	writer.agents["shell:peer"] = &Agent{AgentID: "shell:peer", Kind: "virtual_shell", Status: "online", Meta: map[string]any{"approved": true, "server_id": "peer-identity"}}
	writer.mu.Unlock()
	for _, door := range []int{1, 0} {
		member.mu.Lock()
		member.agents["shell:peer"].Meta[rootDoorMeta] = door
		member.mu.Unlock()
		member.membershipMemberTick(&http.Client{Timeout: 5 * time.Second}, true)
		writer.mu.Lock()
		got := intFromAny(writer.agents["shell:peer"].Meta[rootDoorMeta])
		writer.mu.Unlock()
		if got != door {
			t.Fatalf("the writer sees %d, the member has %d", got, door)
		}
	}
}

// A node of 1279 sends what 1278 did not know beside executor_meta.
// REMOVE_AFTER(1280): no such node is left then.
func TestWriterReadsTheRootFactsOfThePreviousNode(t *testing.T) {
	writer := membershipWriterNode(t, "writer")
	_, nodeID, key := membershipMemberNode(t, "peer", "https://writer.example", "")
	join, _ := json.Marshal(nodeJoinRequest{NodeID: nodeID, NodeKey: key, Name: "shell:peer", Endpoints: []string{"https://peer.example"}, Build: nodeJoinBuild{GitCommit: "test"}, LocalID: "peer-identity"})
	if joined := membershipHTTP(writer, http.MethodPost, "/admin/api/nodes/join", membershipIssueGrant(t, writer, "shell:peer"), join); joined.Code != http.StatusOK {
		t.Fatalf("join: %d %s", joined.Code, joined.Body)
	}
	beat, _ := json.Marshal(map[string]any{"state": "joining", "build": "test", "hub_build_version": 1279, "local_name": "shell:peer", "local_id": "peer-identity",
		"executor_meta":      map[string]any{"build_version": 1279},
		"executor_meta_1279": map[string]any{rootDoorMeta: 1, rootRunsAsMeta: "root"}})
	if w := membershipHTTP(writer, http.MethodPost, "/admin/api/nodes/heartbeat", key, beat); w.Code != http.StatusOK {
		t.Fatalf("heartbeat: %d %s", w.Code, w.Body)
	}
	writer.membershipMu.Lock()
	stored := writer.membership.Nodes[nodeID].ExecutorMeta
	writer.membershipMu.Unlock()
	if intFromAny(stored["build_version"]) != 1279 || intFromAny(stored[rootDoorMeta]) != 1 || stored[rootRunsAsMeta] != "root" {
		t.Fatalf("the writer keeps %v", stored)
	}
}
