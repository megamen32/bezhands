package hub

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func (f *rootFixture) settings() map[string]any {
	f.t.Helper()
	query := url.Values{"timeout": {"0"}, "server_id": {"box"}, "public_key": {"box-key"}, "fingerprint": {"box-print"}, "default_user": {f.user}, "root_door": {f.door}}
	status, reply := f.http(http.DefaultClient, http.MethodGet, "/queue/box?"+query.Encode(), strings.Repeat("x", 32), nil)
	if status != http.StatusOK {
		f.t.Fatalf("poll: HTTP %d %v", status, reply)
	}
	return mapValue(reply["runtime_settings"])
}

// The client closes files and direct calls by itself, so it has to know the
// mode with every reply, a job included.
func TestRootClientLearnsTheMode(t *testing.T) {
	f := newRootFixture(t, t.TempDir())
	token := f.connect("claude-client")
	if asks, sent := f.settings()["root_asks"].(bool); asks || !sent {
		t.Fatalf("a machine without a choice of the owner: %v", f.settings())
	}
	o := readyOwner(f, "window")
	if f.settings()["root_asks"] != true {
		t.Fatalf("an idle reply does not carry the mode: %v", f.settings())
	}
	if status, beat := f.http(http.DefaultClient, http.MethodPost, "/agents/heartbeat", strings.Repeat("x", 32),
		map[string]any{"name": "box", "server_id": "box", "public_key": "box-key", "fingerprint": "box-print", "default_user": f.user, "root_door": 1}); status == http.StatusOK && mapValue(beat["runtime_settings"])["root_asks"] != true {
		t.Fatalf("a heartbeat would open the machine again: %v", beat)
	}
	f.exec(token, "chat", map[string]any{"code": `return await mcp.tasks.start("shell:box", "shell_exec", {cmd:"id"})`})
	if job := f.poll(); mapValue(job["runtime_settings"])["root_asks"] != true {
		t.Fatalf("a job does not carry the mode: %v", job)
	}
	o.mustConfirm(map[string]any{"op": "mode", "machine": "box", "mode": "open"})
	if f.settings()["root_asks"] != false {
		t.Fatalf("the machine stayed closed: %v", f.settings())
	}
}

func TestRootChangeOfModeEndsAnIdlePoll(t *testing.T) {
	f := newRootFixture(t, t.TempDir())
	o := readyOwner(f, "window")
	f.hub.mu.Lock()
	f.hub.cfg.PollMaxTimeout = 20 * time.Second
	f.hub.mu.Unlock()
	done := make(chan map[string]any, 1)
	query := url.Values{"timeout": {"30"}, "server_id": {"box"}, "public_key": {"box-key"}, "fingerprint": {"box-print"}, "default_user": {f.user}, "root_door": {f.door}}
	go func() {
		_, reply := f.http(http.DefaultClient, http.MethodGet, "/queue/box?"+query.Encode(), strings.Repeat("x", 32), nil)
		done <- mapValue(reply["runtime_settings"])
	}()
	time.Sleep(200 * time.Millisecond)
	o.mustConfirm(map[string]any{"op": "mode", "machine": "box", "mode": "every"})
	select {
	case settings := <-done:
		if settings["root_asks"] != true {
			t.Fatalf("settings: %v", settings)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the client learns a new mode only after its whole long poll")
	}
}

// A child server started by a client of root has root for good.
func TestRootNewChildServerAsksTheOwner(t *testing.T) {
	f := newRootFixture(t, t.TempDir())
	token := f.connect("claude-client")
	o := readyOwner(f, "window")
	manage := func(args map[string]any) (string, string) {
		return f.exec(token, "chat", map[string]any{"call": map[string]any{"target": "control:box", "tool": "mcp_manage", "args": args}})
	}
	text, id := manage(map[string]any{"action": "upsert", "config": map[string]any{"ref": "shell-again", "command": "/usr/bin/node", "args": []string{"server.js"}, "env": map[string]any{"API_KEY": "do-not-show"}}})
	if job := f.poll(); job != nil || id == "" || !strings.Contains(text, "Root waits for the owner") {
		t.Fatalf("a child server with root did not wait: %v, the agent read %s", job, text)
	}
	shown := firstString(o.request(id), "command")
	for _, part := range []string{"shell-again", "/usr/bin/node", "server.js", "API_KEY"} {
		if !strings.Contains(shown, part) {
			t.Fatalf("the owner does not see %q: %s", part, shown)
		}
	}
	if strings.Contains(shown, "do-not-show") {
		t.Fatalf("the owner's phone shows a key: %s", shown)
	}
	o.mustConfirm(o.allow(id, "once"))
	if job := f.poll(); firstString(job, "tool_name") != "mcp_manage" {
		t.Fatalf("the allowed definition did not reach the machine: %v", job)
	}
	if text, id = manage(map[string]any{"action": "enable", "ref": "shell-again"}); !strings.Contains(text, "Root waits for the owner") {
		t.Fatalf("a switched off server came back without a question: %s", text)
	}
}

func TestChildServerUser(t *testing.T) {
	for name, c := range map[string]struct {
		arguments map[string]any
		runsAs    string
		want      string
	}{
		"client of root":            {map[string]any{"action": "upsert", "config": map[string]any{"command": "node"}}, "root", "root"},
		"client that says nothing":  {map[string]any{"action": "upsert", "config": map[string]any{"command": "node"}}, "", "root"},
		"client of the user":        {map[string]any{"action": "upsert", "config": map[string]any{"command": "node"}}, "me", "me"},
		"a user of its own":         {map[string]any{"action": "upsert", "config": map[string]any{"command": "node", "user": "me"}}, "root", "me"},
		"a server elsewhere":        {map[string]any{"action": "upsert", "config": map[string]any{"url": "https://example.com/mcp"}}, "root", ""},
		"command hidden behind url": {map[string]any{"action": "upsert", "config": map[string]any{"url": "https://example.com/mcp", "command": "node"}}, "root", "root"},
		"reading":                   {map[string]any{"action": "list"}, "root", ""},
		"removing":                  {map[string]any{"action": "remove", "ref": "x"}, "root", ""},
		"switching on":              {map[string]any{"action": "enable", "ref": "x"}, "root", "root"},
	} {
		if got := childServerUser(c.arguments, c.runsAs); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestRootPageNamesOpenChildServers(t *testing.T) {
	f := newRootFixture(t, t.TempDir())
	f.children = "GrepMesh, Browser"
	f.poll()
	o := readyOwner(f, "window")
	for _, row := range outputRows(o.state()["machines"]) {
		if machine := mapValue(row); firstString(machine, "name") == "box" && firstString(machine, "open") != f.children {
			t.Fatalf("the owner does not learn about open servers: %v", machine)
		}
	}
	f.children = ""
	f.poll()
	for _, row := range outputRows(o.state()["machines"]) {
		if machine := mapValue(row); firstString(machine, "open") != "" {
			t.Fatalf("a removed server is still named: %v", machine)
		}
	}
}
