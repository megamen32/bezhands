package hub

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/megamen32/gptadmin/go-hub/internal/hub/controlstore"
	"github.com/megamen32/gptadmin/go-hub/internal/hub/floating"
)

func (n *floatingNet) manage(id string, args map[string]any) map[string]any {
	n.t.Helper()
	body := map[string]any{"target": "control:hub", "tool": floatingTool, "arguments": args}
	reply := n.post(id, "/mcp-relay/call", body)
	if failureCode(reply) == "instructions_required" {
		body["context"] = reply["context"]
		reply = n.post(id, "/mcp-relay/call", body)
	}
	return mapValue(reply["response"])
}

func (n *floatingNet) share(from string) {
	n.t.Helper()
	for _, node := range n.nodes {
		if err := node.ordered.Merge(context.Background(), n.nodes[from].ordered.Records(floatingDomain)); err != nil {
			n.t.Fatal(err)
		}
		node.loadFloating()
	}
}

func TestFloatingServerIsRefusedWhereItCouldNotWork(t *testing.T) {
	n := newFloatingNet(t, "a", "b", "c")
	set := func(more map[string]any) string {
		args := map[string]any{"action": "set", "name": "phone", "url": "https://phone.example/mcp"}
		for k, v := range more {
			args[k] = v
		}
		return firstString(n.manage("a", args), "error")
	}
	for why, more := range map[string]map[string]any{
		"calling machine itself":       {"url": "http://127.0.0.1:9000/mcp"},
		"small latin letters":          {"name": "Мой телефон"},
		"no access profile":            {"owner_profile_id": "nobody"},
		"plain value or <secret:NAME>": {"headers": map[string]any{"Authorization": "<redacted:configuration>"}},
	} {
		if got := set(more); !strings.Contains(got, why) {
			t.Errorf("want %q, got %q", why, got)
		}
	}
	// A Hub that is silent, or of an older version, could lead tomorrow.
	n.set(n.cut, "c", true)
	if got := set(nil); !strings.Contains(got, "no answer from: c") {
		t.Fatalf("got %q", got)
	}
	if len(n.nodes["a"].floatingAll()) != 0 {
		t.Fatal("something was stored")
	}
}

func TestFloatingHeadersFollowTheSecretWithoutABreak(t *testing.T) {
	n, c := threeHubs(t)
	c.token.Store("sample-token")
	record, err := floating.Record{Name: "counter", URL: c.URL}.Seal(map[string]string{"Authorization": "Bearer sample-token"}, "shared-secret")
	if err != nil {
		t.Fatal(err)
	}
	n.record(record)
	works := func(when string) {
		t.Helper()
		leader := n.leader["a"]
		if reply := n.call(leader, newID()); firstString(reply, "status") != "completed" {
			t.Fatalf("%s: %v", when, reply)
		}
	}
	works("before")
	for _, id := range n.ids {
		dir := n.nodes[id].dir
		_ = n.nodes[id].Close()
		n.crash(id)
		n.start(id, dir, "new-secret", "shared-secret")
		n.set(n.cut, id, false)
		works("after the new secret on " + id)
		n.nodes["a"].resealFloating(t.Context())
		if sealed := n.nodes["a"].floatingAll()["counter"].Header.Print == floating.KeyPrint("new-secret"); sealed != (id == "c") {
			t.Fatalf("after %s: sealed again=%v", id, sealed)
		}
	}
	n.share("a")
	n.elect("", "b")
	works("through another leader")
	// The old secret can go now.
	n.nodes["b"].cfg.PreviousSecret = ""
	works("without the old secret")
}

// machine is a client with one HTTP MCP server that answers mcp_manage.
func (n *floatingNet) machine(id string, child map[string]any) (children func() []any) {
	n.t.Helper()
	s := n.nodes[id].Server
	token := strings.Repeat("f", 32)
	if err := s.RegisterLocalExecutor("host", map[string]string{"server_id": "fixture", "public_key": "fixture-key", "fingerprint": "fixture-fingerprint"}, token); err != nil {
		n.t.Fatal(err)
	}
	set := func(list []any) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.agents["shell:host"].Meta["mcp_agents"] = list
	}
	children = func() []any {
		s.mu.Lock()
		defer s.mu.Unlock()
		return sliceValue(s.agents["shell:host"].Meta["mcp_agents"])
	}
	set([]any{child})
	ts := httptest.NewServer(s.Handler())
	agent := &codeModeShellAgent{name: "host", token: token, base: ts.URL, stop: make(chan struct{}), done: make(chan struct{}),
		handler: func(tool string, args map[string]any) (any, error) {
			answer := map[string]any{"structuredContent": map[string]any{"agents": children()}}
			if tool == "mcp_manage" && args["action"] == "remove" {
				set([]any{})
			}
			return answer, nil
		}}
	go agent.run()
	n.t.Cleanup(ts.Close)
	n.t.Cleanup(agent.close)
	return children
}

func TestFloatingMoveKeepsTheOldAddressAndTheRights(t *testing.T) {
	n, c := newFloatingNet(t, "a"), newCounter(t)
	children := n.machine("a", map[string]any{"ref": "Counter", "name": "Counter", "enabled": true, "transport": "streamable-http", "url": c.URL, "tool_allowlist": []any{"add"}})
	s := n.nodes["a"]
	if _, err := s.updateAccessProfiles(func(profiles map[string]AccessProfile) error {
		profiles["narrow"] = AccessProfile{ID: "narrow", Name: "narrow", AccessMode: accessModeFull, ApprovalMode: approvalModeUnrestricted,
			AllowedTargets: []string{"mcp:shell:host:Counter"}, AllowedTools: []string{"mcp:shell:host:Counter/add"}, Version: 1}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// The address is a loopback one here, so the move itself refuses it.
	refused := n.manage("a", map[string]any{"action": "move", "name": "counter", "from": "mcp:shell:host:Counter"})
	if !strings.Contains(firstString(refused, "error"), "calling machine itself") || len(children()) != 1 {
		t.Fatalf("%v", refused)
	}
	// From here on it is an address that every Hub reaches.
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r.Header.Set("Authorization", "Bearer fixture-owner")
	record, from, err := s.floatingFromMachine(r, floating.Record{Name: "counter"}, "mcp:shell:host:Counter", nil)
	if err != nil || record.URL != c.URL || len(record.Tools) != 1 {
		t.Fatalf("%+v %v", record, err)
	}
	if err := s.storeFloating(record.Name, nil, &record); err != nil {
		t.Fatal(err)
	}
	if saved, err := s.finishFloatingMove(r, record, from); err != nil || saved["problem"] != nil || len(children()) != 0 {
		t.Fatalf("saved=%v err=%v children=%v", saved, err, children())
	}
	if reply := n.call("a", "old", map[string]any{"target": "mcp:shell:host:Counter"}); total(reply) != 1 {
		t.Fatalf("old address: %v", reply)
	}
	for _, slug := range []string{"shell-host-counter", "counter", "net-counter"} {
		if agent, known := s.resolveExposedAgent(slug); !known || agent.AgentID != "mcp:net:counter" {
			t.Fatalf("/server/%s/mcp leads to %q", slug, agent.AgentID)
		}
	}
	if raw := string(orderedJSON(n.post("a", "/mcp-relay/call", map[string]any{"target": "hub", "tool": "discover", "arguments": map[string]any{"query": "counter"}}))); !strings.Contains(raw, "mcp:net:counter") {
		t.Fatalf("discover: %s", raw)
	}
	profiles, _ := s.accessProfilesSnapshot()
	if p := profiles["narrow"]; p.AllowedTargets[0] != "mcp:net:counter" || p.AllowedTools[0] != "mcp:net:counter/add" {
		t.Fatalf("profile: %+v", p)
	}
	if reply := n.call("a", "other", map[string]any{"tool": "read"}); failureCode(reply) != "tool_not_allowed" {
		t.Fatalf("tool outside the list: %v", reply)
	}
}

func TestFloatingMoveNeedsTheHeadersTheMachineHides(t *testing.T) {
	n, c := newFloatingNet(t, "a"), newCounter(t)
	n.machine("a", map[string]any{"ref": "Counter", "enabled": true, "transport": "streamable-http", "url": c.URL, "headers": map[string]any{"Authorization": "<redacted:configuration>"}})
	reply := n.manage("a", map[string]any{"action": "move", "name": "counter", "from": "mcp:shell:host:Counter"})
	if !strings.Contains(firstString(reply, "error"), "needs request headers") {
		t.Fatalf("%v", reply)
	}
}

func TestFloatingServerOfOneProfileStaysPersonal(t *testing.T) {
	n, c := threeHubs(t)
	n.record(floating.Record{Name: "counter", URL: c.URL, Owner: "owner-superuser"})
	if reply := n.call("a", "foreign"); !strings.Contains(firstString(reply, "error"), "exact owner profile") || c.runs.Load() != 0 {
		t.Fatalf("%v", reply)
	}
}

// Asking the other Hubs takes seconds. What an administrator changes in that
// time must not be undone by a copy that was read before it.
func TestFloatingSlowChangeDoesNotUndoANewerOne(t *testing.T) {
	sealed := func(url string) floating.Record {
		record, err := floating.Record{Name: "counter", URL: url}.Seal(map[string]string{"Authorization": "Bearer sample-token"}, "former-secret")
		if err != nil {
			t.Fatal(err)
		}
		return record
	}
	put := func(s *Server, record *floating.Record) {
		if err := commitOrderedChanges(s.ordered, []controlstore.Mutation{{Namespace: floatingDomain, Key: "counter", Record: controlstore.Record{Deleted: record == nil, Value: orderedJSON(record)}}}); err != nil {
			t.Error(err)
		}
		s.loadFloating()
	}
	moved := sealed("https://new.example/mcp")
	for name, newer := range map[string]*floating.Record{"removed": nil, "moved to another address": &moved} {
		for slow, change := range map[string]func(*floatingNet){
			"seal": func(n *floatingNet) { n.nodes["a"].resealFloating(t.Context()) },
			"set": func(n *floatingNet) {
				reply := n.manage("a", map[string]any{"action": "set", "name": "counter", "url": "https://third.example/mcp"})
				if !strings.Contains(firstString(reply, "error"), "changed meanwhile") {
					t.Errorf("set: %v", reply)
				}
			},
		} {
			t.Run(slow+", "+name, func(t *testing.T) {
				n := newFloatingNet(t, "a", "b", "c")
				s := n.nodes["a"].Server
				s.cfg.PreviousSecret = "former-secret"
				n.record(sealed("https://old.example/mcp"))
				n.manage("a", map[string]any{"action": "list"})
				meanwhile := func() { put(s, newer) }
				n.hello.Store(&meanwhile)
				change(n)
				if n.hello.Load() != nil {
					t.Fatal("nobody was asked")
				}
				got, there := s.floatingAll()["counter"]
				if there != (newer != nil) || there && got.Revision() != newer.Revision() {
					t.Fatalf("the older copy came back: %+v", got)
				}
			})
		}
	}
}
