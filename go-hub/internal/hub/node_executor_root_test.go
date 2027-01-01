package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Executor capabilities use the current heartbeat field on the wire.
func TestNodeHeartbeatCarriesExecutorCapabilities(t *testing.T) {
	var heartbeat map[string]any
	previous := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/heartbeat") {
			_ = json.NewDecoder(r.Body).Decode(&heartbeat)
		}
		http.Error(w, "stop here", http.StatusServiceUnavailable)
	}))
	defer previous.Close()
	member, _, _ := membershipMemberNode(t, "peer", previous.URL, "")
	member.mu.Lock()
	member.agents["shell:peer"].Meta["file_transfer_version"] = float64(2)
	member.agents["shell:peer"].Meta[rootDoorMeta] = float64(1)
	member.mu.Unlock()
	member.membershipMemberTick(&http.Client{Timeout: 5 * time.Second}, true)

	meta := mapValue(heartbeat["executor_meta"])
	if intFromAny(meta["file_transfer_version"]) != 2 || intFromAny(meta[rootDoorMeta]) != 1 {
		t.Fatalf("heartbeat lost the executor facts: %v", heartbeat)
	}
	if _, ok := heartbeat["executor_meta_1279"]; ok {
		t.Fatalf("heartbeat used the retired capability field: %v", heartbeat)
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
