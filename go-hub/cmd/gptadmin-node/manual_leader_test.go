package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestManualLeaderParsesTheOwnersArguments(t *testing.T) {
	manualLeaderEuid = func() int { return 0 }
	defer func() { manualLeaderEuid = os.Geteuid }()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ordered.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GPTADMIN_CONFIG_DIR", "")
	var out strings.Builder
	calls := 0
	run := func(_ context.Context, config string, restore bool, ask func(string) bool, _ io.Writer) error {
		calls++
		if config != filepath.Join(dir, "ordered.json") || restore != (calls == 1) {
			t.Errorf("call %d: config %q restore %v", calls, config, restore)
		}
		switch {
		case calls == 1 && ask != nil:
			t.Error("--yes still asked")
		case calls == 2 && (ask == nil || !ask("первый? ") || ask("второй? ")):
			t.Error("the answer on the line did not reach the command")
		}
		return nil
	}
	if err := manualLeader([]string{"--restore", "--yes", "--config-dir", dir}, run, strings.NewReader(""), &out); err != nil {
		t.Fatal(err)
	}
	if err := manualLeader([]string{"--config-dir", dir}, run, strings.NewReader("Да\nнет\n"), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "первый? второй? ") {
		t.Fatalf("the owner must see the question before answering: %q", out.String())
	}
	for _, args := range [][]string{{"--config-dir"}, {"--config-dir", ""}, {"--force"}, {"extra"}} {
		if err := manualLeader(args, run, strings.NewReader(""), &out); err == nil || !strings.Contains(err.Error(), "gptadmin-node manual-leader --restore") {
			t.Errorf("%v: got %v, want the usage", args, err)
		}
	}
	out.Reset()
	if err := manualLeader([]string{"--help"}, run, strings.NewReader(""), &out); err != nil || !strings.Contains(out.String(), "--restore") || calls != 2 {
		t.Fatalf("help: %v, %d calls, %q", err, calls, out.String())
	}
}

// The command touches no file and starts no node before it knows who runs it.
func TestManualLeaderCommandRefusesWithoutRoot(t *testing.T) {
	program := filepath.Join(t.TempDir(), "gptadmin-node")
	if out, err := exec.Command("go", "build", "-o", program, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	state := t.TempDir()
	env := []string{"HOME=" + state, "GPTADMIN_CONFIG_DIR=" + state, "PATH=" + os.Getenv("PATH")}
	help := exec.Command(program, "manual-leader", "--help")
	help.Env = env
	if out, err := help.Output(); err != nil || !strings.Contains(string(out), "gptadmin-node manual-leader --restore") {
		t.Fatalf("help: %v %s", err, out)
	}
	refused := exec.Command(program, "manual-leader", "--yes")
	refused.Env = env
	out, err := refused.CombinedOutput()
	// Root goes on to look for the node's configuration; anyone else is stopped at once.
	want := "нужен root"
	if os.Geteuid() == 0 {
		want = "ordered.json"
	}
	if err == nil || !strings.Contains(string(out), want) {
		t.Fatalf("got %v %s, want %q", err, out, want)
	}
	if left, _ := filepath.Glob(filepath.Join(state, "*")); len(left) != 0 {
		t.Fatalf("the refusal left state behind: %v", left)
	}
}
