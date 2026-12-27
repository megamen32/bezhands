package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A hub that does not hold the record must not report success, and must not
// invent an owner for a task nobody can see.
func TestTaskControlAtOwnerFailsClosedWithoutOwner(t *testing.T) {
	s := New(Config{ConfigDir: t.TempDir(), DefaultTimeout: 2 * time.Second})
	defer s.Close()
	request := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	for _, tc := range []struct{ name, id, hint string }{
		{"unknown task", "t1_missing", ""},
		{"scoped id of another hub", "ot1.YWJj.t1_1_x", ""},
	} {
		result, rpcErr := s.taskControlAtOwner(request, tc.id, ownerHint{OwnerID: tc.hint})
		if result != nil || rpcErr == nil {
			t.Fatalf("%s: control without an owner returned result=%#v err=%#v", tc.name, result, rpcErr)
		}
	}
}

// A script's cancel arrives inside a tools/call of exec. The owner checks the
// MCP routing headers against the body, so the forwarded cancel names itself.
func TestTaskControlFromAScriptReachesTheOwner(t *testing.T) {
	id, err := encodeOwnerHandle("task", "ownerB", "t1_1_x")
	if err != nil {
		t.Fatal(err)
	}
	var cancelled []string
	peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.URL.Path == ownerReadPath {
			writeJSON(w, http.StatusOK, ownerReadReply{OwnerID: "ownerB", ID: id, Value: map[string]any{"taskId": id, "status": "working"}})
			return
		}
		if refused := validateMCP20260728RoutingHeaders(r, body); refused != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"jsonrpc": "2.0", "id": 1, "error": refused})
			return
		}
		cancelled = append(cancelled, firstString(body, "method")+" "+firstString(mapValue(body["params"]), "taskId"))
		writeJSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"resultType": "complete"}})
	}))
	defer peer.Close()
	s := New(Config{ConfigDir: t.TempDir(), DefaultTimeout: 2 * time.Second})
	defer s.Close()
	s.nodePeerClient = peer.Client()
	s.nodePeers["shell:b"] = nodePeerRoute{URL: peer.URL, NodeID: "ownerB"}
	s.membershipView = &nodeMembershipView{Nodes: []*nodeMember{{NodeID: "ownerB", Name: "shell:b", State: nodeStateReady, Capabilities: []string{"executor"}, Endpoints: []string{peer.URL}}}}
	request := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	request.Header.Set("Authorization", "Bearer fixture")
	request.Header.Set("MCP-Protocol-Version", mcpProtocolVersion)
	request.Header.Set("Mcp-Method", "tools/call")
	request.Header.Set("Mcp-Name", "exec")
	result, rpcErr := s.taskControlAtOwner(request, id, ownerHint{})
	if rpcErr != nil || firstString(mapValue(result), "resultType") != "complete" {
		t.Fatalf("cancel did not reach the owner: result=%v err=%v", result, rpcErr)
	}
	if len(cancelled) != 1 || cancelled[0] != "tasks/cancel "+id {
		t.Fatalf("owner saw %v", cancelled)
	}
	if request.Header.Get("Mcp-Method") != "tools/call" {
		t.Fatal("the caller's own request was changed")
	}
}
