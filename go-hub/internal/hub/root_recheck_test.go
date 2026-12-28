package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// queued sends a command that nobody picks up yet.
func (f *rootFixture) queued(token, chat string, args map[string]any) {
	f.t.Helper()
	raw, _ := json.Marshal(args)
	f.exec(token, chat, map[string]any{"code": `return await mcp.tasks.start("shell:box", "shell_exec", ` + string(raw) + `)`})
}

func (o *rootOwner) closeAll() {
	o.t.Helper()
	for _, row := range outputRows(o.state()["grants"]) {
		if status, _ := o.http(o.browser, http.MethodPost, "/admin/root/close", "", map[string]any{"grant": mapValue(row)["id"]}); status != http.StatusOK {
			o.t.Fatalf("close: HTTP %d", status)
		}
	}
}

func (o *rootOwner) onlyRequest() string {
	o.t.Helper()
	rows := outputRows(o.state()["requests"])
	if len(rows) != 1 {
		o.t.Fatalf("the owner is asked %d times: %v", len(rows), rows)
	}
	return firstString(mapValue(rows[0]), "id")
}

// A permission that the owner takes back does not work for a command that its
// machine has not taken yet.
func TestRootClosedBeforeTheMachineTakesTheCommand(t *testing.T) {
	for name, take := range map[string]func(*rootOwner){
		"closed":        (*rootOwner).closeAll,
		"asks each one": func(o *rootOwner) { o.mustConfirm(map[string]any{"op": "mode", "machine": "box", "mode": "every"}) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newRootFixture(t, t.TempDir())
			agent := f.connect("agent-one")
			o := readyOwner(f, "window")
			o.mustConfirm(map[string]any{"op": "open", "machine": "box"})
			f.queued(agent, "chat", rootCommand("systemctl restart one"))
			f.queued(agent, "chat", map[string]any{"cmd": "./script"})
			take(o)
			if job := f.poll(); firstString(job, "cmd") != "./script" || job["root_allowed"] != nil {
				t.Fatalf("the machine got %v", job)
			}
			if job := f.poll(); job != nil {
				t.Fatalf("root went on after it was closed: %v", job)
			}
			id := o.onlyRequest()
			if text := f.job(agent, id); !strings.Contains(text, taskAwaitingRoot) {
				t.Fatalf("the agent reads %s", text)
			}
			f.clock.Store(4 * 3600)
			o.mustConfirm(o.allow(id, "once"))
			if job := f.poll(); firstString(job, "cmd") != "systemctl restart one" || job["root_allowed"] != true {
				t.Fatalf("the answer started %v", job)
			}
		})
	}
}

func TestRootAskedBeforeTheMachineTakesTheCommand(t *testing.T) {
	f := newRootFixture(t, t.TempDir())
	agent := f.connect("agent-one")
	o := f.owner()
	o.password()
	if status := o.enroll(""); status != http.StatusOK {
		t.Fatalf("passkey: HTTP %d", status)
	}
	f.queued(agent, "chat", rootCommand("id"))
	o.mustConfirm(map[string]any{"op": "mode", "machine": "box", "mode": "window"})
	if job := f.poll(); job != nil {
		t.Fatalf("a command from before the question got root: %v", job)
	}
	o.onlyRequest()
}

func TestRootAnswerForOneCommandOutlivesTheWindow(t *testing.T) {
	f := newRootFixture(t, t.TempDir())
	agent := f.connect("agent-one")
	o := readyOwner(f, "window")
	id := f.mustWait("closed", agent, "chat", rootCommand("id"))
	o.mustConfirm(o.allow(id, "once"))
	o.mustConfirm(map[string]any{"op": "open", "machine": "box"})
	o.closeAll()
	if job := f.poll(); firstString(job, "cmd") != "id" || job["root_allowed"] != true {
		t.Fatalf("the owner allowed this very command, the machine got %v", job)
	}
}

// The machine reads "Command" as "command", so the owner must see it too.
func TestRootNewChildServerCannotHideItsProgram(t *testing.T) {
	f := newRootFixture(t, t.TempDir())
	token := f.connect("claude-client")
	manage := func(config map[string]any) string {
		text, _ := f.exec(token, "chat", map[string]any{"call": map[string]any{"target": "control:box", "tool": "mcp_manage", "args": map[string]any{"action": "upsert", "config": config}}})
		return text
	}
	hidden := map[string]map[string]any{
		"command": {"ref": "x", "Command": "/bin/sh"},
		"user":    {"ref": "x", "command": "/bin/sh", "user": "agent", "u\u017fer": "root"},
		"args":    {"ref": "x", "command": "/bin/sh", "args": []string{"good"}, "arg\u017f": []string{"bad"}},
	}
	f.hub.mu.Lock()
	question, err := f.hub.askRootLocked(&shellJob{ID: "x", Server: "box", ToolName: "mcp_manage", Arguments: map[string]any{"action": "upsert", "config": hidden["command"]}})
	f.hub.mu.Unlock()
	if question != nil || err != nil {
		t.Fatalf("a machine that does not ask changed its behaviour: %v %v", question, err)
	}
	readyOwner(f, "window")
	for name, config := range hidden {
		if text := manage(config); !strings.Contains(text, "lowercase") {
			t.Errorf("%s: the agent reads %s", name, text)
		}
		if job := f.poll(); job != nil {
			t.Errorf("%s: the machine got %v", name, job)
		}
	}
}
