//go:build !windows

package shell

import (
	"bytes"
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const loggedValue = "synthetic-value-that-must-stay-private"

// sudo 1.9 writes the variables it is asked to keep into the system log
// together with their values. This listens in place of that log, so it needs
// root and a host without a running one: a bare container.
func TestRealSudoDoesNotLogTheEnvironment(t *testing.T) {
	if _, err := exec.LookPath("sudo"); err != nil || os.Geteuid() != 0 {
		t.Skip("needs sudo and root")
	}
	log, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: "/dev/log", Net: "unixgram"})
	if err != nil {
		t.Skip("the system log is in use: ", err)
	}
	defer os.Remove("/dev/log")
	defer log.Close()
	_ = os.Chmod("/dev/log", 0o666)
	res := Run(context.Background(), Request{Cmd: `printf %s "$SECRET_IN_ENV"`, RunAsUser: "nobody", Cwd: "/",
		Env: map[string]string{"SECRET_IN_ENV": loggedValue}, SpillDir: t.TempDir()}, 8192)
	if res.Stdout != loggedValue {
		t.Fatalf("the command did not get its environment: %+v", res)
	}
	var written strings.Builder
	buffer := make([]byte, 64<<10)
	_ = log.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	for {
		n, err := log.Read(buffer)
		if err != nil {
			break
		}
		written.Write(buffer[:n])
	}
	if !strings.Contains(written.String(), "COMMAND=") {
		t.Skip("sudo did not write here")
	}
	if strings.Contains(written.String(), loggedValue) {
		t.Errorf("the log carries the value: %s", written.String())
	}
}

// fakeSudo records what sudo could log and runs the command as this user.
func fakeSudo(t *testing.T) (seen string) {
	t.Helper()
	dir := t.TempDir()
	seen = filepath.Join(dir, "seen")
	script := "#!/bin/sh\n{ printf '%s\\n' \"$@\"; env; } > '" + seen + "'\nwhile [ \"$1\" != -- ]; do shift; done\nshift\nexec \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "sudo"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return seen
}

func TestAnotherUsersCommandGetsItsEnvironmentPastSudo(t *testing.T) {
	seen := fakeSudo(t)
	awkward := "it's \"$HOME\" `id` \\ back\\n\ttab\r\nsecond line\n\n" + loggedValue
	big := strings.Repeat("0123456789abcdef", 6<<10)
	print := `printf '%s|%s|' "$ONE" "$TWO"; cat`
	for name, tc := range map[string]struct {
		req  Request
		want string
	}{
		"shell":            {Request{Cmd: print, Env: map[string]string{"ONE": awkward, "TWO": ""}}, awkward + "||"},
		"shell with stdin": {Request{Cmd: print, Env: map[string]string{"ONE": loggedValue, "TWO": "2"}, Stdin: "line 1\nline 2"}, loggedValue + "|2|line 1\nline 2"},
		"argv":             {Request{Argv: []string{"sh", "-c", print + `; printf '|%s' "$@"`, "x", "a b", "$ONE"}, Env: map[string]string{"ONE": loggedValue}}, loggedValue + "|||a b|$ONE"},
		"own PATH":         {Request{Argv: []string{"sh", "-c", `echo "$PATH"`}, Env: map[string]string{"PATH": "/nowhere"}}, "/nowhere\n"},
		"big value":        {Request{Cmd: `printf %s "$ONE"`, Env: map[string]string{"ONE": big}}, big},
		"no environment":   {Request{Cmd: "cat", Stdin: "plain"}, "plain"},
	} {
		t.Run(name, func(t *testing.T) {
			tc.req.RunAsUser, tc.req.SpillDir = "somebody", t.TempDir()
			res := Run(context.Background(), tc.req, 1<<20)
			if res.ReturnCode != 0 || res.Stdout != tc.want || res.Stderr != "" {
				t.Errorf("code %d, %d bytes of %d, stderr %.200q", res.ReturnCode, len(res.Stdout), len(tc.want), res.Stderr)
			}
			loggable, err := os.ReadFile(seen)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(loggable), "--preserve-env") {
				t.Error("sudo is asked to keep variables, which it logs with their values")
			}
			for _, value := range tc.req.Env {
				if len(value) > 8 && bytes.Contains(loggable, []byte(value)) {
					t.Error("sudo sees a value")
				}
			}
		})
	}
	res := Run(context.Background(), Request{Argv: []string{"no-such-program"}, Env: map[string]string{"ONE": "1"}, RunAsUser: "somebody", SpillDir: t.TempDir()}, 8192)
	if res.ReturnCode != 127 && res.ReturnCode != 126 || !strings.Contains(res.Stderr, "no-such-program") {
		t.Errorf("missing program: %+v", res)
	}
}
