//go:build !windows

package shell

import (
	"context"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// A program that a command leaves in the background outlives it, also when the
// command is over before the goroutine that watches for its cancellation runs.
func TestProgramLeftInTheBackgroundSurvivesAFastCommand(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	var pids []string
	defer func() {
		for _, text := range pids {
			if pid, err := strconv.Atoi(text); err == nil && pid > 1 {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	}()
	for range 600 {
		result := Run(context.Background(), Request{Cmd: "sleep 60 >/dev/null 2>&1 & echo $!", Timeout: 20, SpillDir: t.TempDir()}, 1<<16)
		pids = append(pids, strings.TrimSpace(result.Stdout))
	}
	out, _ := exec.Command("ps", "-o", "stat=", "-p", strings.Join(pids, ",")).Output()
	alive := 0
	for _, state := range strings.Fields(string(out)) {
		if !strings.HasPrefix(state, "Z") {
			alive++
		}
	}
	if alive != len(pids) {
		t.Fatalf("%d of %d programs are gone", len(pids)-alive, len(pids))
	}
}
