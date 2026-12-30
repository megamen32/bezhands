package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	shell "github.com/megamen32/gptadmin/go-shellmcp/runtime"
)

func childErrorClient(t *testing.T, dir, registry, token string) *shell.Server {
	t.Helper()
	client := shell.New(shell.Config{
		Name: "fixture-client", Token: token, MCPConfig: registry,
		IdentityDir: filepath.Join(dir, "identity"), SpillDir: filepath.Join(dir, "spill"),
		OutboxDir: filepath.Join(dir, "outbox"), DefaultHome: dir, DefaultCwd: dir,
	})
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestChildMissingExecutablePublicSchema(t *testing.T) {
	const token = "fixture-control-and-client-token-123456789"
	dir := t.TempDir()
	registry := filepath.Join(dir, "mcp-supervisor.json")
	missing := filepath.Join(dir, "not-installed")
	if err := os.WriteFile(registry, []byte(fmt.Sprintf(
		`[{"ref":"weather","name":"Weather","transport":"stdio","command":%q,"enabled":true}]`,
		missing)), 0600); err != nil {
		t.Fatal(err)
	}
	owner := peerTestHub(t, token, nil)
	client := childErrorClient(t, dir, registry, token)
	name, identity, err := client.LocalIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.RegisterLocalExecutor(name, identity, token); err != nil {
		t.Fatal(err)
	}
	owner.SetNodeRuntimeCounters(client)
	var advertised []map[string]any
	client.SetLocalCatalogSink(func(children []map[string]any) {
		advertised = children
		owner.UpdateLocalChildCatalog(name, children)
	})
	if len(advertised) != 1 || advertised[0]["ref"] != "weather" {
		t.Fatalf("fixture has no registered weather child: %#v", advertised)
	}

	origin := httptest.NewServer(owner.Handler())
	t.Cleanup(origin.Close)
	var siblingCalls atomic.Int32
	sibling := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		siblingCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"completed","response":{"tools":[{"name":"forecast"}]}}`))
	}))
	t.Cleanup(sibling.Close)
	parentID := "shell:" + name
	ingress := peerTestHub(t, token, map[string]string{parentID: origin.URL, "shell:sibling": sibling.URL})
	ingress.mu.Lock()
	for _, id := range []string{parentID, "shell:sibling"} {
		ingress.agents[id] = &Agent{AgentID: id, Status: "online", Kind: "virtual_shell", LastSeen: nowFloat(), Meta: map[string]any{
			"approved": true, "mcp_agents": []any{map[string]any{"ref": "weather", "name": "Weather", "enabled": true}},
		}}
	}
	ingress.mu.Unlock()

	call := func(hub *Server, tool string, args map[string]any) map[string]any {
		t.Helper()
		body, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 71, "method": "tools/call",
			"params": map[string]any{"name": tool, "arguments": args},
		})
		w := peerTestMCPCall(hub, string(body), token)
		var reply map[string]any
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reply) != nil {
			t.Fatalf("%s HTTP %d: %s", tool, w.Code, w.Body)
		}
		return mapValue(mapValue(reply["result"])["structuredContent"])
	}
	healthy := call(ingress, "schema", map[string]any{"target": "mcp:shell:sibling:weather"})
	if data, _ := json.Marshal(healthy); healthy["status"] != "completed" || !bytes.Contains(data, []byte("forecast")) {
		t.Fatalf("healthy same-named child did not return its schema: %s", data)
	}
	target := "mcp:" + parentID + ":weather"
	for _, tc := range []struct {
		name, detail string
		hub          *Server
	}{{"owning hub", "full", owner}, {"ingress hub", "", ingress}} {
		t.Run(tc.name, func(t *testing.T) {
			got := call(tc.hub, "schema", map[string]any{"target": target, "detail": tc.detail})
			data, _ := json.Marshal(got)
			failure := mapValue(got["error"])
			next := mapValue(failure["next_call"])
			// A schema answer names its target the short way where that is unique.
			tc.hub.mu.Lock()
			short := shortTargetFromAgents(target, targetAgentMap(tc.hub.publicAgentsLocked(nil)))
			tc.hub.mu.Unlock()
			if got["server_id"] != short || got["status"] != "failed" || failure["code"] != "child_schema_unavailable" ||
				failure["reason"] != "executable_not_found" || !strings.Contains(firstString(failure, "message"), "executable was not found") {
				t.Fatalf("schema did not diagnose the missing executable on the online client: %s", data)
			}
			if len(next) != 2 || next["tool"] != "discover" || mapValue(next["arguments"])["query"] != target ||
				bytes.Contains(data, []byte("not-installed")) || bytes.Contains(data, []byte("shell:sibling")) {
				t.Fatalf("expected one targeted read-only next call with no command/path or sibling disclosure: %s", data)
			}
			discovered := call(tc.hub, firstString(next, "tool"), mapValue(next["arguments"]))
			if data, _ := json.Marshal(discovered); !bytes.Contains(data, []byte(short)) || bytes.Contains(data, []byte("shell:sibling")) {
				t.Fatalf("next_call did not find only the requested child: %s", data)
			}
		})
	}
	if siblingCalls.Load() != 1 {
		t.Fatalf("expected only the initial successful schema call to the healthy sibling, got %d calls", siblingCalls.Load())
	}
}

func TestRepeatedChildSchemaFailuresKeepRequestIDs(t *testing.T) {
	s, _, calls := directSchemaFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"detail": "owner busy"})
	})
	var logOutput bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logOutput)
	defer log.SetOutput(previous)

	ids := map[string]bool{}
	for range 3 {
		w := membershipHTTP(s, http.MethodPost, "/mcp-relay/tools", "schema-test-token",
			[]byte(`{"target":"mcp:shell:peer:sample"}`))
		var got map[string]any
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("schema HTTP %d: %s", w.Code, w.Body)
		}
		failure := mapValue(got["error"])
		diag := mapValue(failure["diagnostic"])
		id := firstString(diag, "correlation_id")
		if failure["code"] != "child_schema_unavailable" || diag["stage"] != "remote_owner" ||
			diag["reason_code"] != "owner_capacity" || diag["upstream_status"] != float64(http.StatusTooManyRequests) || id == "" {
			t.Fatalf("missing failure or request correlation ID: %s", w.Body)
		}
		if ids[id] {
			t.Fatalf("schema re-used a request correlation ID: %q", id)
		}
		ids[id] = true
	}
	log.SetOutput(previous)
	var matching int
	for _, line := range strings.Split(logOutput.String(), "\n") {
		for id := range ids {
			if strings.Contains(line, "child_schema_failure correlation_id="+id+" ") {
				matching++
			}
		}
	}
	if matching != 1 || calls.Load() != 3 {
		t.Fatalf("got %d log rows for %d actual requests; want 1 for 3", matching, calls.Load())
	}
}

func TestChildRegistryPrivateAfterCLIAndMCPWrites(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the POSIX registry permission contract does not apply to Windows")
	}
	const token = "fixture-client-token"
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "mcp.json"), []byte(
		`{"mcpServers":{"weather":{"agent_id":"weather","name":"before","url":"https://fixture.invalid/mcp"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", filepath.Join("..", "..", "..", "cli.py"), "mcp", "render")
	cmd.Env = append(os.Environ(), "HOME="+dir, "GPTADMIN_INSTALL_MODE=user", "GPTADMIN_USER_HOME="+dir,
		"GPTADMIN_HOME="+dir, "GPTADMIN_CONFIG_DIR="+dir, "GPTADMIN_AUTH_MODE=")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("mcp render: %v: %s", err, output)
	}
	registry := filepath.Join(dir, "mcp-supervisor.json")
	mode := func() os.FileMode {
		fi, err := os.Stat(registry)
		if err != nil {
			t.Fatal(err)
		}
		return fi.Mode().Perm()
	}
	cliMode := mode()
	client := childErrorClient(t, dir, registry, token)
	origin := httptest.NewServer(client.Handler())
	t.Cleanup(origin.Close)
	call := func(tool string, args map[string]any, write bool) map[string]any {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": tool, "arguments": args}})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin.URL+"/mcp", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		if write {
			req.Header.Set("Idempotency-Key", "fixture-weather-rename")
		}
		response, err := origin.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var reply map[string]any
		err = json.NewDecoder(response.Body).Decode(&reply)
		if err != nil || response.StatusCode != 200 || reply["error"] != nil {
			t.Fatalf("%s HTTP %d: %v %#v", tool, response.StatusCode, err, reply)
		}
		return mapValue(mapValue(reply["result"])["structuredContent"])
	}
	list := func(name string) string {
		t.Helper()
		agents, _ := call("mcp_manage", map[string]any{"action": "list"}, false)["agents"].([]any)
		if len(agents) != 1 {
			t.Fatalf("client could not read the registry: %#v", agents)
		}
		agent := mapValue(agents[0])
		if agent["name"] != name || firstString(agent, "config_revision") == "" {
			t.Fatalf("unexpected registered definition: %#v", agent)
		}
		return firstString(agent, "config_revision")
	}
	revision := list("before")
	updated := call("mcp_manage", map[string]any{"action": "upsert", "expected_revision": revision,
		"config": map[string]any{"ref": "weather", "name": "after", "url": "https://fixture.invalid/mcp", "enabled": true}}, true)
	if updated["unchanged"] != false || list("after") == revision {
		t.Fatalf("expected a real registry update: %#v", updated)
	}
	if mcpMode := mode(); cliMode != 0600 || mcpMode != 0600 {
		t.Fatalf("mcp-supervisor.json mode: CLI=%04o mcp_manage=%04o, want 0600 after both", cliMode, mcpMode)
	}
}
