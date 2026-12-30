package hub

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPreferredSlotOnboarding(t *testing.T) {
	s, r, _ := instructionFixture(t)
	got := rootMCPResultForContractTest(t, s, r, "server/discover", map[string]any{})
	for _, text := range []string{"browser_use", "computer_use", "secrets", `discover({query:"slots"})`} {
		if !strings.Contains(firstString(got, "instructions"), text) {
			t.Fatalf("missing %s in MCP instructions", text)
		}
	}
}

func TestPreferredSlotDiscovery(t *testing.T) {
	s := newSecretTestServer(t)
	id := "shell:fixture"
	s.mu.Lock()
	s.agents[id] = &Agent{AgentID: id, Kind: "virtual_shell", Status: "online", Meta: map[string]any{"approved": true, "os": "windows", "slot_choices": "disabled,inherit,inherit"}}
	s.mu.Unlock()
	discover := func() string {
		rec := callSecretMCP(t, s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"discover","arguments":{"query":"slots"}}}`)
		var response struct {
			Result struct{ StructuredContent map[string]any }
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		return compactJSON(response.Result.StructuredContent)
	}
	got := discover()
	if !strings.Contains(got, `"browser_use":{"state":"disabled"}`) || !strings.Contains(got, "secret_request") || strings.Contains(got, "agent-desktop") {
		t.Fatal(got)
	}
	settings := map[string]any{"defaults": map[string]any{"secrets": "disabled"}, id: map[string]any{"secrets": "windows-hello", "browser_use": "bezbrowser"}}
	if _, status := s.callHubTool("settings_set", map[string]any{"settings": map[string]any{"preferred_slots": settings}}); status != 200 {
		t.Fatal(status)
	}
	got = discover()
	if !strings.Contains(got, "human_required") || strings.Contains(got, "secret_request") || strings.Contains(got, "bezbrowser") {
		t.Fatal(got)
	}
}

func TestPreferredSlotVisibility(t *testing.T) {
	s, r := codeModeFixture(t)
	defer s.Close()
	id := "shell:fixture"
	protocol := map[string]any{"state": "ready", "tools_count": 1}
	child := map[string]any{"ref": "bezbrowser", "enabled": true, "health": map[string]any{"protocol": protocol}}
	s.mu.Lock()
	s.agents[id] = &Agent{AgentID: id, Kind: "virtual_shell", Status: "online", Meta: map[string]any{"approved": true, "mcp_agents": []any{child}}}
	s.mu.Unlock()
	args := map[string]any{"query": "slots"}
	got := compactJSON(s.appsSDKCallForRequest(r, "discover", args))
	if !strings.Contains(got, "browser_status") || !strings.Contains(got, "protocol_ready") {
		t.Fatal(got)
	}
	denied := requestWithAccessProfile(r, AccessProfile{ID: "restricted", AccessMode: accessModeReadonly, AllowedTargets: []string{"hub", id}, AllowedTools: []string{"discover"}})
	got = compactJSON(s.appsSDKCallForRequest(denied, "discover", args))
	if strings.Contains(got, "browser_status") || strings.Contains(got, "secret_request") || strings.Contains(got, "bezbrowser") {
		t.Fatal(got)
	}
	s.mu.Lock()
	protocol["tools_count"] = 0
	s.mu.Unlock()
	if got = compactJSON(s.appsSDKCallForRequest(r, "discover", args)); strings.Contains(got, "browser_status") {
		t.Fatal("missing tool advertised", got)
	}
	s.mu.Lock()
	protocol["state"] = "auth_required"
	s.mu.Unlock()
	if got = compactJSON(s.appsSDKCallForRequest(r, "discover", args)); !strings.Contains(got, "permission_required") || strings.Contains(got, "browser_status") {
		t.Fatal(got)
	}
}

func TestSlotPriority(t *testing.T) {
	for _, tc := range []struct{ global, machine, local, want string }{
		{"disabled", "inherit", "inherit", "disabled"},
		{"disabled", "builtin", "inherit", "builtin"},
		{"builtin", "windows-hello", "disabled", "disabled"},
		{"builtin", "inherit", "edge-autofill", "edge-autofill"},
		{"", "", "", "builtin"},
	} {
		if got := effectiveSlot("secrets", tc.global, tc.machine, tc.local, slotDefaults["secrets"]); got != tc.want {
			t.Fatalf("%+v got %s", tc, got)
		}
	}
}

// What a 1278 client sends is enough: a stopped program starts on the first
// call, so the agent gets its address and not "unavailable".
func TestSlotProvidersByHealth(t *testing.T) {
	s, r := codeModeFixture(t)
	defer s.Close()
	id := "shell:fixture"
	child := func(ref, protocol, process string) map[string]any {
		return map[string]any{"ref": ref, "enabled": true, "transport": "stdio", "health": map[string]any{
			"protocol": map[string]any{"state": protocol}, "process": map[string]any{"state": process}}}
	}
	slots := func(settings map[string]any, children ...any) map[string]any {
		s.mu.Lock()
		s.settings.Values["preferred_slots"] = settings
		s.agents[id] = &Agent{AgentID: id, Kind: "virtual_shell", Status: "online", Meta: map[string]any{"approved": true, "mcp_agents": children}}
		s.mu.Unlock()
		for _, raw := range s.preferredSlots(r)["slots"].([]map[string]any) {
			if firstString(raw, "machine") == id {
				return raw
			}
		}
		t.Fatal("no machine")
		return nil
	}
	for _, tc := range []struct{ protocol, process, state, next string }{
		{"unknown", "stopped", "starts_on_call", "browser_status"},
		{"failed", "exited", "starts_on_call", "browser_status"},
		{"ready", "running", "protocol_ready", "browser_status"},
		{"failed", "running", "unavailable", `action:"restart"`},
	} {
		got := mapValue(slots(nil, child("bezbrowser", tc.protocol, tc.process))["browser_use"])
		if firstString(got, "state") != tc.state || !strings.Contains(firstString(got, "next"), tc.next) {
			t.Fatalf("%+v: %v", tc, got)
		}
	}

	nova, desktop := child("nova", "ready", "running"), child("agent-desktop", "ready", "running")
	provider := func(settings map[string]any, children ...any) string {
		return firstString(mapValue(slots(settings, children...)["computer_use"]), "provider")
	}
	if got := provider(nil, nova, desktop); got != "nova" {
		t.Fatal("a machine with its own desktop application got", got)
	}
	if got := provider(nil, desktop); got != "agent-desktop" {
		t.Fatal("default lost:", got)
	}
	if got := provider(map[string]any{id: map[string]any{"computer_use": "agent-desktop"}}, nova, desktop); got != "agent-desktop" {
		t.Fatal("explicit choice ignored:", got)
	}
	if _, err := validateSlotSettings(map[string]any{"defaults": map[string]any{"computer_use": "nova"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := validateSlotSettings(map[string]any{"defaults": map[string]any{"browser_use": "nova"}}); err == nil {
		t.Fatal("a desktop provider accepted for the browser")
	}
}
