package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDiscoverShortPeer(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var a map[string]any
		if json.NewDecoder(r.Body).Decode(&a) != nil || a["target"] != "mcp:shell:peer:sample" || a["tool"] != "sample_tool" {
			t.Errorf("wrong call: %v", a)
		}
		writeJSON(w, 200, map[string]any{"status": "completed", "response": map[string]any{"marker": "child-owner"}})
	}))
	defer peer.Close()
	s := peerTestHub(t, "mount-owner", map[string]string{"shell:peer": peer.URL})
	childPeerRouteRegister(t, s)
	s.mu.Lock()
	for i := 1; i < 6; i++ {
		id := fmt.Sprintf("shell:other%d", i)
		s.agents[id] = &Agent{AgentID: id, Status: "online"}
	}
	var children []any
	for i := 0; i < 15; i++ {
		ref := fmt.Sprintf("sample%d", i)
		if i == 0 {
			ref = "sample"
		}
		protocol := map[string]any{"state": "ready", "tools_count": 4}
		if i == 14 {
			protocol["state"] = "failed"
			protocol["last_error"] = "no reply"
		}
		children = append(children, map[string]any{"ref": ref, "name": ref, "enabled": true, "transport": "streamable-http", "health": map[string]any{"protocol": protocol}})
	}
	s.agents["shell:peer"].Meta["mcp_agents"] = children
	s.mu.Unlock()
	call := func(query, detail string) (string, []any) {
		args := map[string]any{"query": query}
		if detail != "" {
			args["detail"] = detail
		}
		reply := rootRPCProfile(t, s, "tools/call", map[string]any{"name": "discover", "arguments": args}, nil)
		b, _ := json.Marshal(reply)
		return string(b), outputRows(mapValue(mapValue(reply["result"])["structuredContent"])["servers"])
	}
	wire, rows := call("peer", "")
	full, all := call("peer", "full")
	t.Logf("default %d full %d", len(wire), len(full))
	if len(wire)*3 > 6357 || strings.Count(wire, "connect_hint") != 1 || strings.Count(full, "public_mcp_endpoint") < 15 {
		t.Errorf("size or connection details: %.600s", wire)
	}
	if len(rows) != 16 || len(all) != 16 || !strings.Contains(wire, "no reply") || !strings.Contains(full, "child_ref") {
		t.Error("incomplete discovery")
	}
	_, exact := call("sample", "")
	if len(exact) != 1 {
		t.Errorf("exact returned %d", len(exact))
	}
	for _, v := range rows {
		row := mapValue(v)
		if row["name"] == "sample" {
			code := fmt.Sprintf(`return await mcp.call(%q,"sample_tool",{});`, row["server_id"])
			got := rootRPCProfile(t, s, "tools/call", map[string]any{"name": "exec", "arguments": map[string]any{"code": code}}, nil)
			if !strings.Contains(compactJSON(got), "child-owner") {
				t.Fatalf("call failed: %.500s", compactJSON(got))
			}
			return
		}
	}
	t.Fatal("missing sample")
}

func discoveryFixture() map[string]any {
	return map[string]any{"servers": []any{
		map[string]any{"server_id": "shell:a", "status": "online", "name": "Shell: a"},
		map[string]any{"server_id": "shell:b", "status": "stale"},
		map[string]any{"server_id": "shell:c", "status": "awaiting_approval"},
		map[string]any{"server_id": "shell:d", "status": "failed"},
	}}
}

func TestCompactDiscoveryListsEveryStateWithMarks(t *testing.T) {
	out := compactDiscovery(discoveryFixture(), map[string]any{})
	rows := outputRows(out["servers"])
	if len(rows) != 4 {
		t.Fatalf("stale, failed and offline targets stay visible by default: %v", out["servers"])
	}
	states := map[string]bool{}
	for _, row := range rows {
		states[firstString(mapValue(row), "state")] = true
	}
	if !states["online"] || !states["stale"] || !states["failed"] || !states["awaiting_approval"] {
		t.Fatalf("every machine carries its state mark: %v", out["servers"])
	}
	pending, _ := out["pending_approvals"].([]string)
	if len(pending) != 1 || pending[0] != "shell:c" || out["approve_with"] == nil {
		t.Fatalf("devices waiting for approval must be named with the tool to use: %v", out)
	}
}

func TestCompactDiscoveryFullAndFilteredStayComplete(t *testing.T) {
	full := compactDiscovery(discoveryFixture(), map[string]any{"detail": "full"})
	if rows := outputRows(full["servers"]); len(rows) != 4 || full["not_listed"] != nil {
		t.Fatalf("detail=full must list every target: %v", full)
	}
	stale := compactDiscovery(discoveryFixture(), map[string]any{"status": "stale"})
	if rows := outputRows(stale["servers"]); len(rows) != 1 || stale["not_listed"] != nil {
		t.Fatalf("a status filter must list matching targets: %v", stale)
	}
}

func TestChildSearchUnreachableStatuses(t *testing.T) {
	for _, status := range []string{"failed", "stale", "offline", "awaiting_approval", " Failed "} {
		if !childSearchUnreachable(Agent{Status: status}) {
			t.Fatalf("%q must be treated as unreachable", status)
		}
	}
	if childSearchUnreachable(Agent{Status: "online"}) {
		t.Fatal("an online child must be refreshed")
	}
}
