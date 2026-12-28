package server

import (
	"context"
	"testing"
	"time"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/hub"
)

// manageJob runs a job as the Hub sends it. It reports whether the machine
// changed what check looks at.
func (f *rootDoorFixture) manageJob(id string, allowed bool, args map[string]any, check func() bool) bool {
	f.t.Helper()
	if err := f.startPolledJob(context.Background(), hub.QueueJob{ID: id, ToolName: "mcp_manage", Arguments: args, RootAllowed: allowed}); err != nil {
		f.t.Fatal(err)
	}
	for until := time.Now().Add(700 * time.Millisecond); time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
		if check() {
			return true
		}
	}
	return false
}

func TestRootDoorChildServerNeedsTheAnswerOfTheOwner(t *testing.T) {
	f := newRootDoorFixture(t)
	known := func(ref string) func() bool {
		return func() bool { _, err := f.supervisor.Agent(ref); return err == nil }
	}
	upsert := func(config map[string]any) map[string]any {
		return map[string]any{"action": "upsert", "config": config}
	}
	f.hubSays(true)
	for name, config := range map[string]map[string]any{
		"plain":       {"command": "/bin/true"},
		"otherletter": {"Command": "/bin/true"},
		"longs":       {"command": "/bin/true", "user": "nobody", "u\u017fer": "root"},
		"besideurl":   {"command": "/bin/true", "url": "https://example.com/mcp"},
	} {
		config["ref"] = name
		if f.manageJob("closed-"+name, false, upsert(config), known(name)) {
			t.Errorf("%s: a server of root was added without the owner", name)
		}
	}
	for name, config := range map[string]map[string]any{
		"mine":   {"command": "/bin/true", "user": "nobody"},
		"remote": {"url": "https://example.com/mcp"},
	} {
		config["ref"] = name
		if !f.manageJob("free-"+name, false, upsert(config), known(name)) {
			t.Errorf("%s: a server without root needs no answer", name)
		}
	}
	if !f.manageJob("allowed", true, upsert(map[string]any{"ref": "allowed", "command": "/bin/true"}), known("allowed")) {
		t.Error("the owner allowed it, and it was not added")
	}

	if err := f.supervisor.SetEnabled("allowed", false); err != nil {
		t.Fatal(err)
	}
	enabled := func() bool { agent, _ := f.supervisor.Agent("allowed"); return agent.Enabled }
	for _, action := range []string{"enable", "restart"} {
		if f.manageJob("closed-"+action, false, map[string]any{"action": action, "ref": "allowed"}, enabled) {
			t.Errorf("%s started a server of root without the owner", action)
		}
	}
	if _, err := f.callHubTool(context.Background(), "mcp_manage", map[string]any{"action": "restart", "ref": "allowed"}); err != errChildNeedsOwner {
		t.Errorf("restart of a switched off server: %v", err)
	}
	if !f.manageJob("allowed-enable", true, map[string]any{"action": "enable", "ref": "allowed"}, enabled) {
		t.Error("the owner allowed it, and it stayed off")
	}
}
