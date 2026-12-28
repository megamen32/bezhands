//go:build linux || darwin

package shell

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/sudodoor"
)

// The test program is also the program under the name sudo.
func TestMain(m *testing.M) {
	if sudodoor.Main() {
		return
	}
	os.Exit(m.Run())
}

// sudoRun runs a command of nobody, who may not use sudo by the rules of the
// machine. The client is root.
func sudoRun(t *testing.T, rule SudoRule, req Request) Result {
	t.Helper()
	if os.Geteuid() != 0 {
		if os.Getenv("BEZHANDS_TEST_AS_ROOT") != "" {
			t.Fatal("this run promised root")
		}
		t.Skip("needs root")
	}
	if _, err := exec.LookPath("sudo"); err != nil {
		t.Skip("needs sudo")
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// The ordinary user has to reach the test program: `go test` keeps it in a
	// private folder of its own.
	for at := filepath.Dir(program); strings.Contains(at, "go-build"); at = filepath.Dir(at) {
		_ = os.Chmod(at, 0o755)
	}
	req.DefaultUser, req.DefaultCwd, req.Sudo, req.SpillDir = "nobody", "/", rule, t.TempDir()
	if req.Timeout == 0 {
		req.Timeout = 20
	}
	return Run(context.Background(), req, 1<<20)
}

func TestSudoDoorGivesRootToAnAllowedCommand(t *testing.T) {
	for name, c := range map[string]struct {
		req       Request
		out, tail string
		code      int
	}{
		"plain":            {req: Request{Cmd: "id -un; sudo id -un"}, out: "nobody\nroot\n"},
		"argv":             {req: Request{Argv: []string{"sudo", "id", "-un"}}, out: "root\n"},
		"another user":     {req: Request{Cmd: "sudo -u nobody id -un"}, out: "nobody\n"},
		"input and pipes":  {req: Request{Cmd: "cat | sudo cat | sudo tr a-z A-Z", Stdin: "text"}, out: "TEXT"},
		"exit code":        {req: Request{Cmd: "sudo sh -c 'echo gone >&2; exit 7'"}, code: 7, tail: "gone"},
		"working folder":   {req: Request{Cmd: "cd /usr && sudo pwd"}, out: "/usr\n"},
		"variable":         {req: Request{Cmd: "sudo A=1 sh -c 'echo $A'"}, out: "1\n"},
		"who asked":        {req: Request{Cmd: "sudo sh -c 'echo $SUDO_USER'"}, out: "nobody\n"},
		"inside a script":  {req: Request{Cmd: "printf 'sudo id -un' | sh"}, out: "root\n"},
		"sudo inside sudo": {req: Request{Cmd: "sudo sh -c 'sudo id -un'"}, out: "root\n"},
		"environment":      {req: Request{Cmd: "echo $NAME; sudo id -un", Env: map[string]string{"NAME": "it's"}}, out: "it's\nroot\n"},
		"own PATH":         {req: Request{Cmd: "sudo id -un", Env: map[string]string{"PATH": "/usr/bin:/bin"}}, out: "root\n"},
	} {
		got := sudoRun(t, SudoAllowed, c.req)
		if got.ReturnCode != c.code || got.Stdout != c.out || !strings.Contains(got.Stderr, c.tail) || got.Error != "" {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(os.TempDir(), "bezhands-sudo-*")); len(left) > 0 {
		t.Errorf("folders stayed behind: %v", left)
	}
}

func TestSudoDoorIsClosedWithoutTheOwner(t *testing.T) {
	got := sudoRun(t, SudoClosed, Request{Cmd: "sudo id -un"})
	if got.ReturnCode == 0 || strings.Contains(got.Stdout, "root") || !strings.Contains(got.Stderr, "given by the owner") {
		t.Fatalf("%+v", got)
	}
}

// The permission belongs to one command: what it leaves behind has none.
func TestSudoDoorClosesWithItsCommand(t *testing.T) {
	out := filepath.Join(t.TempDir(), "late")
	for at := filepath.Dir(out); at != "/" && at != os.TempDir(); at = filepath.Dir(at) {
		_ = os.Chmod(at, 0o777)
	}
	got := sudoRun(t, SudoAllowed, Request{Cmd: "(sleep 1; sudo id -un > " + out + " 2>&1) >/dev/null 2>&1 & sudo id -un"})
	if got.Stdout != "root\n" {
		t.Fatalf("%+v", got)
	}
	time.Sleep(1500 * time.Millisecond)
	if late, _ := os.ReadFile(out); strings.Contains(string(late), "root\n") && !strings.Contains(string(late), "sudo") {
		t.Fatalf("a program left behind still has root: %s", late)
	}
}

func TestSudoDoorStopsRootWithItsCommand(t *testing.T) {
	started := time.Now()
	got := sudoRun(t, SudoAllowed, Request{Cmd: "sudo sleep 47", Timeout: 1})
	if !got.TimedOut || time.Since(started) > 8*time.Second {
		t.Fatalf("%v %+v", time.Since(started), got)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if exec.Command("pgrep", "-f", "^sleep 47").Run() != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("a root program outlived its command")
}

// Without the owner's choice nothing stands between the command and sudo.
func TestSudoDoorIsAbsentWhereNobodyIsAsked(t *testing.T) {
	got := sudoRun(t, "", Request{Cmd: "command -v sudo"})
	if strings.Contains(got.Stdout, "bezhands") {
		t.Fatalf("%+v", got)
	}
}
