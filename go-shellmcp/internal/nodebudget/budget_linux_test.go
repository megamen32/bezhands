package nodebudget

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestMemoryControllerList(t *testing.T) {
	for _, tc := range []struct {
		name, controllers string
		want              bool
	}{
		{"dietpi", "cpuset cpu io pids\\n", false},
		{"normal", "cpuset cpu io memory pids\\n", true},
		{"only", "memory", true},
		{"not a substring", "cpu memoryless pids", false},
		{"empty", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := hasMemoryController(tc.controllers); got != tc.want {
				t.Fatalf("hasMemoryController(%q) = %v; want %v", tc.controllers, got, tc.want)
			}
		})
	}
}

func TestMemoryControllerReadFailureIsNotHidden(t *testing.T) {
	dir := t.TempDir()
	if err := requireMemoryController(dir); err == nil || errors.Is(err, ErrMemoryController) {
		t.Fatalf("missing cgroup.controllers must preserve the read error: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cgroup.controllers"), []byte("cpu pids"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := requireMemoryController(dir); !errors.Is(err, ErrMemoryController) {
		t.Fatalf("missing memory must produce the permanent error: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cgroup.controllers"), []byte("cpu memory pids"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := requireMemoryController(dir); err != nil {
		t.Fatalf("available memory controller rejected: %v", err)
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
