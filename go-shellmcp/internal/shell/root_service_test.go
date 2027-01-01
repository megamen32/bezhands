//go:build linux || darwin

package shell

import (
	"context"
	"crypto/ed25519"
	"os"
	"os/exec"
	"os/user"
	"strings"
	"testing"
	"time"

	"github.com/megamen32/gptadmin/go-shellmcp/connectionrights"
	"github.com/megamen32/gptadmin/go-shellmcp/internal/rootservice"
)

// The real service manager of the machine starts the real program here:
// BEZHANDS_TEST_ROOT_SERVICE is the built client, sudo needs no password, and
// the run itself is an ordinary user.
func TestLiveRootServiceGivesRootForOnePermit(t *testing.T) {
	program := os.Getenv("BEZHANDS_TEST_ROOT_SERVICE")
	if program == "" {
		t.Skip("installs a system service: for a disposable machine")
	}
	if os.Geteuid() == 0 || rootservice.Present() {
		t.Fatal("needs an ordinary user and a machine without the service")
	}
	signer, err := connectionrights.SigningKey("the secret of the test Hub")
	if err != nil {
		t.Fatal(err)
	}
	manage := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("sudo", append([]string{program, "root-service"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
	}
	defer func() {
		manage("remove")
		if rootservice.Present() {
			t.Error("the service is still there")
		}
	}()
	manage("install", "--machine", "box", "--key", connectionrights.EncodeKey(signer.Public().(ed25519.PublicKey)))
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	permit := func(job string) rootservice.Permit {
		return rootservice.Permit{Job: job, Signed: connectionrights.SignRoot(signer, "box", job, time.Now().Add(time.Minute))}
	}
	run := func(req Request) Result {
		req.DefaultUser, req.SpillDir, req.Timeout = me.Username, t.TempDir(), 30
		return Run(context.Background(), req, 1<<20)
	}
	for name, c := range map[string]struct {
		req  Request
		want string
	}{
		"root":       {Request{RunAsUser: "root", Cmd: "id -un; echo $MARK; cat", Env: map[string]string{"MARK": "it's given"}, Stdin: "text", Root: permit("a")}, "root\nit's given\ntext"},
		"argv":       {Request{RunAsUser: "root", Argv: []string{"id", "-un"}, Root: permit("b")}, "root\n"},
		"sudo":       {Request{Cmd: "id -un; sudo id -un; command -v sudo | grep -c bezhands", Sudo: SudoAllowed, Root: permit("c")}, me.Username + "\nroot\n1\n"},
		"no service": {Request{Cmd: "id -un"}, me.Username + "\n"},
	} {
		if got := run(c.req); got.ReturnCode != 0 || got.Stdout != c.want {
			t.Errorf("%s: want %q, got %+v", name, c.want, got)
		}
	}
	for name, req := range map[string]Request{
		"no permit":    {RunAsUser: "root", Cmd: "id -un"},
		"a used one":   {RunAsUser: "root", Cmd: "id -un", Root: permit("a")},
		"not for here": {RunAsUser: "root", Cmd: "id -un", Root: rootservice.Permit{Job: "d", Signed: permit("e").Signed}},
	} {
		if got := run(req); got.Error == "" || strings.Contains(got.Stdout, "root") {
			t.Errorf("%s ran: %+v", name, got)
		}
	}
	// Ten in a row: a service manager may slow down a program that starts often.
	started := time.Now()
	for i := range 10 {
		if got := run(Request{RunAsUser: "root", Cmd: "id -u", Root: permit("many-" + string(rune('a'+i)))}); got.Stdout != "0\n" {
			t.Fatalf("command %d: %+v", i, got)
		}
	}
	if took := time.Since(started); took > 15*time.Second {
		t.Errorf("ten commands took %s", took)
	}
	if left, _ := exec.Command("pgrep", "-f", "bezhands-root root-service").Output(); len(left) != 0 {
		t.Errorf("the service stays in memory: %s", left)
	}
}
