package nodebudget

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestMissingBudgetController(t *testing.T) {
	for _, tc := range []struct{ controllers, want string }{
		{"cpuset cpu io pids\n", "memory"},
		{"cpu pids\n", "memory"},
		{"cpuset cpu io notmemory pids", "memory"},
		{"memory pids", "cpu"},
		{"cpuset cpu\tmemory io pids\n", ""},
		{"cpu memory", ""},
	} {
		if got := missingBudgetController(tc.controllers); got != tc.want {
			t.Errorf("%q: missing controller = %q, want %q", tc.controllers, got, tc.want)
		}
	}
}

func TestInvalidWorkGroupNeverRunsInParent(t *testing.T) {
	dir := t.TempDir()
	file, err := os.Open(dir) // Real descriptor, deliberately not a cgroup.
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	work = file
	defer func() { work = nil }()
	marker := filepath.Join(dir, "ran")
	cmd := exec.Command("/usr/bin/touch", marker)
	if err := Start(cmd); err == nil {
		_ = cmd.Wait()
		t.Fatal("invalid workload placement was accepted")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("workload ran despite placement failure")
	}
}
