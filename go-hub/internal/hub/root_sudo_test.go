package hub

import (
	"crypto/ed25519"
	"net/http"
	"strings"
	"testing"

	"github.com/megamen32/gptadmin/go-shellmcp/connectionrights"
)

func TestUsesSudo(t *testing.T) {
	for cmd, want := range map[string]bool{
		"sudo systemctl restart nginx":               true,
		"  sudo -u postgres psql":                    true,
		"cd /srv && sudo make install":               true,
		"cat x | sudo tee /etc/x":                    true,
		"if true; then sudo id; fi":                  true,
		"echo start\nsudo id":                        true,
		"DEBIAN_FRONTEND=noninteractive sudo id":     true,
		"bash -c 'sudo id'":                          true,
		"bash -lc \"sudo id\"":                       true,
		"x=$(sudo cat /etc/shadow)":                  true,
		"nohup sudo id &":                            true,
		"! sudo -n true":                             true,
		"ls /etc/sudoers.d":                          false,
		"grep sudo /var/log/auth.log":                false,
		"echo 'use sudo here'":                       false,
		"man sudo":                                   false,
		"which sudo":                                 false,
		"cat sudo.txt; ./sudo-helper":                false,
		"ssh host 'sudo id'":                         false,
		"ssh -p 22 me@host \"cd /srv && sudo make\"": false,
		"ssh host 'sudo id' && sudo id":              true,
		"# sudo id":                                  false,
	} {
		if got := usesSudo(cmd, nil); got != want {
			t.Errorf("%q: %v", cmd, got)
		}
	}
	for want, commands := range map[bool][][]any{
		true:  {{"sudo", "id"}, {"/usr/bin/sudo", "id"}, {"bash", "-c", "sudo id"}, {"env", "A=1", "sudo", "id"}},
		false: {{"echo", "sudo id"}, {"ssh", "host", "sudo id"}, {"grep", "sudo", "file"}, {"bash", "-c", "id"}},
	} {
		for _, argv := range commands {
			if got := usesSudo("", argv); got != want {
				t.Errorf("%q: %v", argv, got)
			}
		}
	}
}

func TestRootSudoInACommandAsksOnce(t *testing.T) {
	f := newRootFixture(t, t.TempDir())
	token := f.connect("claude-client")
	command := func(cmd string) map[string]any { return map[string]any{"cmd": cmd} }

	f.mustRun("nobody asked to be asked", token, "chat", command("sudo id"))
	o := readyOwner(f, "window")
	f.mustRun("a command without root", token, "chat", command("id"))

	id := f.mustWait("the word sudo", token, "chat", command("cd /srv && sudo make install"))
	if user := firstString(o.request(id), "user"); user != "root" {
		t.Fatalf("the owner reads %q instead of root", user)
	}
	o.mustConfirm(o.allow(id, "session"))
	if job := f.poll(); job["root_allowed"] != true {
		t.Fatalf("the machine does not learn that sudo may work: %v", job)
	}
	// A script may hold sudo where nobody sees it.
	f.exec(token, "chat", map[string]any{"code": `return await mcp.tasks.start("shell:box", "shell_exec", {cmd:"./deploy.sh"})`})
	if job := f.poll(); job["root_allowed"] != true {
		t.Fatalf("an open permission does not reach a script: %v", job)
	}
	f.exec(token, "another chat", map[string]any{"code": `return await mcp.tasks.start("shell:box", "shell_exec", {cmd:"./deploy.sh"})`})
	if job := f.poll(); job == nil || job["root_allowed"] != nil {
		t.Fatalf("a script of another chat got root: %v", job)
	}
	text, _ := f.command(token, "another chat", command("sudo id"))
	if !strings.Contains(text, "Root waits for the owner") {
		t.Fatalf("another chat got root: %s", text)
	}
}

// Windows gives root only by run_as_user: the word sudo has nobody behind it.
func TestRootIsAskedOnWindows(t *testing.T) {
	f := newRootFixture(t, t.TempDir())
	f.system, f.user = "windows", "signed-in-user"
	agent := f.connect("agent-one")
	readyOwner(f, "window")
	f.mustRun("an ordinary command", agent, "a", map[string]any{"cmd": "dir"})
	f.mustRun("the word sudo", agent, "a", map[string]any{"cmd": "sudo dir"})
	f.mustWait("an administrator", agent, "a", map[string]any{"cmd": "net user", "run_as_user": "root"})
}

// A client that could not close its keys is not called protected, neither
// before the owner turns the question on nor after.
func TestRootPageSaysThatWindowsIsNotProtected(t *testing.T) {
	f := newRootFixture(t, t.TempDir())
	f.system, f.user = "windows", "signed-in-user"
	o := readyOwner(f, "window")
	f.door = "0"
	f.poll()
	row := mapValue(outputRows(o.state()["machines"])[0])
	if row["can_ask"] != false || row["mode"] != "window" || !strings.Contains(firstString(row, "why"), "папку со своими ключами") {
		t.Fatalf("the page calls an open machine protected: %v", row)
	}
}

// The client of such a machine has no root of its own. Its root service trusts
// only what this Hub signs after an answer.
func TestRootThroughTheServiceNeedsASignedAnswer(t *testing.T) {
	f := newRootFixture(t, t.TempDir())
	f.door, f.runsAs, f.user = "2", "agent", "agent"
	agent := f.connect("agent-one")
	o := f.owner()
	o.password()
	if status := o.enroll(""); status != http.StatusOK {
		t.Fatal(status)
	}
	f.poll()
	command := map[string]any{"cmd": "id", "run_as_user": "root"}
	start := func(arguments string) {
		f.exec(agent, "a", map[string]any{"code": `return await mcp.tasks.start("shell:box", "shell_exec", ` + arguments + `)`})
	}
	start(`{"cmd": "id", "run_as_user": "root"}`)
	if job := f.poll(); job == nil || job["root_permit"] != nil {
		t.Fatalf("a machine without a chosen mode got root: %v", job)
	}
	if status := o.confirm(map[string]any{"op": "mode", "machine": "box", "mode": "window"}); status != http.StatusOK {
		t.Fatalf("the mode: HTTP %d", status)
	}
	start(`{"cmd": "id"}`)
	if job := f.poll(); job == nil || job["root_permit"] != nil {
		t.Fatalf("an ordinary command: %v", job)
	}
	id := f.mustWait("root", agent, "a", command)
	if status := o.confirm(o.allow(id, "once")); status != http.StatusOK {
		t.Fatalf("the answer: HTTP %d", status)
	}
	job := f.poll()
	signer, err := connectionrights.SigningKey(f.hub.cfg.OAuthClientSecret)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := connectionrights.VerifyRoot(signer.Public().(ed25519.PublicKey), "box", firstString(job, "id"), firstString(job, "root_permit")); !ok {
		t.Fatalf("no permit for the answered command: %v", job)
	}
}
