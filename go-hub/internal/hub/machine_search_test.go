package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func machineSearchFixtureAgents(s *Server) {
	s.agents["shell:airlockrun-vps-c653c860"] = &Agent{AgentID: "shell:airlockrun-vps-c653c860", Name: "airlockrun-vps-c653c860", Kind: "shell", Status: "offline", LastSeen: 1700000000,
		Meta: map[string]any{"hostname": "wps.airlock.bezrabotnyi.com", "url": "https://wps.airlock.bezrabotnyi.com:8443"}}
	s.agents["shell:home-base"] = &Agent{AgentID: "shell:home-base", Name: "home-base", Kind: "shell", Status: "online", LastSeen: 1700000001,
		Meta: map[string]any{"label": "Home Base"}}
	s.agents["shell:node-100"] = &Agent{AgentID: "shell:node-100", Name: "node-100", Kind: "shell", Status: "online", LastSeen: 1700000002, Meta: map[string]any{"fingerprint": "f100"}}
	s.agents["shell:node-44"] = &Agent{AgentID: "shell:node-44", Name: "node-44", Kind: "shell", Status: "online", LastSeen: 1700000003, Meta: map[string]any{"fingerprint": "f44"}}
	s.agents["mcp:node-100:grepmesh"] = &Agent{AgentID: "mcp:node-100:grepmesh", Name: "grepmesh", Kind: "real_mcp", Status: "online", Meta: map[string]any{"child_ref": "grepmesh", "parent_server_id": "shell:node-100"}}
	s.agents["mcp:node-44:grepmesh"] = &Agent{AgentID: "mcp:node-44:grepmesh", Name: "grepmesh", Kind: "real_mcp", Status: "online", Meta: map[string]any{"child_ref": "grepmesh", "parent_server_id": "shell:node-44"}}
}

func machineSearchFixture(t *testing.T) *Server {
	t.Helper()
	s := New(Config{})
	t.Cleanup(func() { _ = s.Close() })
	machineSearchFixtureAgents(s)
	return s
}

func machineCardRows(t *testing.T, out map[string]any, key string) []map[string]any {
	t.Helper()
	rows := outputRows(out[key])
	mapped := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		mapped = append(mapped, mapValue(row))
	}
	return mapped
}

func machineCardByName(t *testing.T, rows []map[string]any, name string) map[string]any {
	t.Helper()
	for _, row := range rows {
		if strings.Contains(firstString(row, "name"), name) || strings.Contains(firstString(row, "server_id"), name) {
			return row
		}
	}
	t.Fatalf("machine %s not in rows: %v", name, rows)
	return nil
}

// Acceptance 1: search kind=machine finds the Airlock machine by fuzzy tokens,
// returns state and address in one row, and marks the match as nearest because
// no field equals the whole query.
func TestMachineSearchFindsAirlockWPSWithStateAndAddress(t *testing.T) {
	s, r := codeModeFixture(t)
	defer s.Close()
	machineSearchFixtureAgents(s)
	out := mapValue(s.searchToolsForRequest(r, map[string]any{"kind": "machine", "query": "Airlock WPS"}))
	if firstString(out, "status") != "completed" {
		t.Fatalf("machine search failed: %v", out)
	}
	rows := machineCardRows(t, out, "machines")
	if len(rows) != 1 {
		t.Fatalf("expected exactly the airlock machine, got: %v", rows)
	}
	row := rows[0]
	if !strings.Contains(firstString(row, "name"), "airlockrun-vps-c653c860") {
		t.Fatalf("wrong machine: %v", row)
	}
	if firstString(row, "state") != "offline" {
		t.Fatalf("state hidden or wrong: %v", row)
	}
	if !strings.Contains(firstString(row, "address"), "wps.airlock.bezrabotnyi.com") {
		t.Fatalf("address missing from card: %v", row)
	}
	if firstString(row, "match") != "nearest" {
		t.Fatalf("fuzzy match not marked as nearest: %v", row)
	}
}

// Acceptance 2: discover lists every state by default; the offline machine is
// a named row with a state mark, not a count in not_listed. The status filter
// still narrows.
func TestDiscoverShowsOfflineMachinesByDefault(t *testing.T) {
	s := machineSearchFixture(t)
	w := httptest.NewRecorder()
	s.mcpRelayServers(w, httptest.NewRequest("GET", "/mcp-relay/servers", nil))
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("bad JSON: %s", w.Body.String())
	}
	rows := machineCardRows(t, out, "servers")
	row := machineCardByName(t, rows, "airlockrun-vps-c653c860")
	if firstString(row, "state") != "offline" {
		t.Fatalf("offline machine hidden or unmarked: %v", row)
	}
	if counts := out["not_listed"]; counts != nil {
		t.Fatalf("offline machines collapsed into counts: %v", counts)
	}
	w = httptest.NewRecorder()
	s.mcpRelayServers(w, httptest.NewRequest("GET", "/mcp-relay/servers?status=offline", nil))
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	rows = machineCardRows(t, out, "servers")
	if len(rows) != 1 || firstString(rows[0], "state") != "offline" {
		t.Fatalf("status filter broken: %v", rows)
	}
}

// Acceptance 3: discover({query}) matches label, hostname, url and tokens,
// and returns the address on the row. The offline machine is found without a
// status filter.
func TestDiscoverQueryMatchesLabelHostnameAndTokens(t *testing.T) {
	s := machineSearchFixture(t)
	for query, want := range map[string]string{
		"Airlock WPS": "airlockrun-vps-c653c860",
		"Home Base":   "home-base",
	} {
		w := httptest.NewRecorder()
		s.mcpRelayServers(w, httptest.NewRequest("GET", "/mcp-relay/servers?query="+strings.ReplaceAll(query, " ", "%20"), nil))
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("bad JSON: %s", w.Body.String())
		}
		rows := machineCardRows(t, out, "servers")
		if len(rows) != 1 {
			t.Fatalf("query %q: expected one machine, got %v", query, rows)
		}
		row := rows[0]
		if !strings.Contains(firstString(row, "name"), want) {
			t.Fatalf("query %q: wrong machine %v", query, row)
		}
		if query == "Airlock WPS" && !strings.Contains(firstString(row, "address"), "wps.airlock.bezrabotnyi.com") {
			t.Fatalf("query %q: address missing: %v", query, row)
		}
	}
}

// Acceptance 4: an ambiguous short name lists candidate ids with host-suffix
// forms instead of failing as unknown; the host-suffixed form resolves.
func TestAmbiguousMachineNameListsCandidates(t *testing.T) {
	s := machineSearchFixture(t)
	body := `{"target":"grepmesh","tool":"list_tools","detail":"full"}`
	r := requestWithAccessProfile(httptest.NewRequest(http.MethodPost, "/mcp-relay/tools", strings.NewReader(body)), AccessProfile{ID: "machines", AccessMode: "full", AllowedTargets: []string{"hub", "mcp:node-100:grepmesh", "mcp:node-44:grepmesh"}, AllowedTools: []string{"schema", "list_tools"}})
	w := httptest.NewRecorder()
	s.mcpRelayTools(w, r)
	response := w.Body.String()
	if strings.Contains(response, "unknown MCP relay server") {
		t.Fatalf("ambiguous name reported as unknown: %s", response)
	}
	for _, candidate := range []string{"mcp:node-100:grepmesh", "mcp:node-44:grepmesh", "grepmesh@node-100", "grepmesh@node-44"} {
		if !strings.Contains(response, candidate) {
			t.Fatalf("candidate %s missing from ambiguity report: %s", candidate, response)
		}
	}
	if canonical, status, detail := s.selectMCPRelayTarget("grepmesh@node-100"); status != http.StatusOK || canonical != "mcp:node-100:grepmesh" {
		t.Fatalf("host-suffixed name did not resolve: %s %d %s", canonical, status, detail)
	}
}

// Acceptance 5: label is a first-class registration field. A rename keeps the
// registry identity and only changes the label.
func TestRegistrationLabelIsFirstClassAndRenameKeepsIdentity(t *testing.T) {
	s := New(Config{RelayAgentToken: "unit-token"})
	t.Cleanup(func() { _ = s.Close() })
	register := func(label string) {
		t.Helper()
		payload := fmt.Sprintf(`{"agent_id":"shell:airlockrun-vps-c653c860","name":"airlockrun-vps-c653c860","kind":"shell","label":%q,"meta":{"fingerprint":"fp-1","hostname":"wps.airlock.bezrabotnyi.com"}}`, label)
		r := httptest.NewRequest(http.MethodPost, "/mcp-relay/register", strings.NewReader(payload))
		r.Header.Set("Authorization", "Bearer unit-token")
		w := httptest.NewRecorder()
		s.mcpRelayRegister(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("register failed: HTTP%d %s", w.Code, w.Body.String())
		}
	}
	register("Airlock WPS")
	w := httptest.NewRecorder()
	s.mcpRelayServers(w, httptest.NewRequest("GET", "/mcp-relay/servers?query=Airlock%20WPS", nil))
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	rows := machineCardRows(t, out, "servers")
	if len(rows) != 1 || firstString(rows[0], "label") != "Airlock WPS" {
		t.Fatalf("label not searchable or missing: %v", rows)
	}
	register("Airlock WPS Backup")
	agent := s.agents["shell:airlockrun-vps-c653c860"]
	if agent == nil || agent.Label != "Airlock WPS Backup" {
		t.Fatalf("rename lost: %+v", agent)
	}
	if firstString(agent.Meta, "fingerprint") != "fp-1" || agent.AgentID != "shell:airlockrun-vps-c653c860" {
		t.Fatalf("identity changed on rename: %+v", agent)
	}
}

// Acceptance 6: on a machine whose executor does not check signed rights, the
// card reports the caller's own reach — the same args-aware gate that admits a
// shell_exec. The owner sees commands_allowed true and the call is admitted;
// a narrowed read-only connection sees false and the call refuses. The brief
// card never carries a connection_rights flag again, and the detailed answer
// keeps the executor's own check under a name that cannot read as a denial.
func TestMachineCardReportsCallerCommandsNotExecutorRights(t *testing.T) {
	s := machineSearchFixture(t)
	s.mu.Lock()
	s.agents["shell:spare"] = &Agent{AgentID: "shell:spare", Name: "spare", Kind: "virtual_shell", Status: "online", LastSeen: nowFloat(),
		Meta: map[string]any{"approved": true, "executor_checks_signed_rights": false}}
	s.mu.Unlock()
	owner := requestWithAuthClaims(httptest.NewRequest(http.MethodGet, "/mcp-relay/servers?query=spare", nil),
		map[string]any{"sub": "owner", "client_id": "owner", "connection_id": "owner", "scope": "gptadmin.read gptadmin.exec", "access_mode": accessModeFull})
	w := httptest.NewRecorder()
	s.mcpRelayServers(w, owner)
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("bad JSON: %s", w.Body.String())
	}
	row := machineCardByName(t, machineCardRows(t, out, "servers"), "spare")
	if _, legacy := row["connection_rights"]; legacy {
		t.Fatalf("brief card still names the executor check: %v", row)
	}
	if row["commands_allowed"] != true {
		t.Fatalf("owner is not shown command access: %v", row)
	}
	limited := requestWithAccessProfile(httptest.NewRequest(http.MethodGet, "/mcp-relay/servers?query=spare", nil),
		AccessProfile{ID: "limited", Version: 1, AccessMode: accessModeReadonly, ApprovalMode: approvalModeReadOnly, AllowedTargets: []string{"hub", "shell:spare"}, AllowedTools: []string{"*"}})
	w = httptest.NewRecorder()
	s.mcpRelayServers(w, limited)
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	row = machineCardByName(t, machineCardRows(t, out, "servers"), "spare")
	if row["commands_allowed"] != false {
		t.Fatalf("narrowed caller is not shown the refusal: %v", row)
	}
	if _, legacy := row["connection_rights"]; legacy {
		t.Fatalf("brief card still names the executor check: %v", row)
	}
	refused, status := s.executeMCPTool(limited, "shell:spare", "shell_exec", map[string]any{"cmd": "echo no"}, true, time.Second, "limited-once")
	if status != http.StatusForbidden || firstString(refused, "status") != "failed" {
		t.Fatalf("narrowed call was not refused: %d %v", status, refused)
	}
	admitted, ok := s.executeMCPTool(owner, "shell:spare", "shell_exec", map[string]any{"cmd": "echo yes"}, true, time.Second, "owner-once")
	if ok != http.StatusOK || firstString(admitted, "job_id") == "" {
		t.Fatalf("owner call was not admitted: %d %v", ok, admitted)
	}
	if job := s.shellJobs[firstString(admitted, "job_id")]; job == nil || job.Status != "queued" {
		t.Fatalf("owner command never reached the executor queue: %v", s.shellJobs)
	}
	w = httptest.NewRecorder()
	s.mcpRelayServers(w, requestWithAuthClaims(httptest.NewRequest(http.MethodGet, "/mcp-relay/servers?query=spare&detail=full", nil),
		map[string]any{"sub": "owner", "client_id": "owner", "scope": "gptadmin.read gptadmin.exec", "access_mode": accessModeFull}))
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	row = machineCardByName(t, machineCardRows(t, out, "servers"), "spare")
	meta := mapValue(row["meta"])
	if meta["executor_checks_signed_rights"] != false {
		t.Fatalf("detailed answer lost the executor check: %v", meta)
	}
	if _, legacy := meta["connection_rights"]; legacy {
		t.Fatalf("old field name still sits beside the new one: %v", meta)
	}
}
