//go:build windows

package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A minute-long command goes on while its scheduled task is stopped and the
// node starts again. The new node returns the one answer of the one run.
func TestWindowsCommandSurvivesNodeRestart(t *testing.T) {
	n := startRestartableNode(t)
	job := n.submit("echo start>>effect& ping -n 61 127.0.0.1 >nul& echo end>>effect& echo answer& exit 3")
	n.awaitEffect("start")
	n.stop(syscall.SIGKILL)
	n.start()
	workers := filepath.Join(n.root, "cfg", "shellmcp-workers")
	if traces, _ := filepath.Glob(filepath.Join(workers, "[^.]*")); len(traces) != 1 {
		t.Fatalf("the running command has %d traces on disk, want 1: %v", len(traces), traces)
	}
	out := n.finishedWithin(job, 3*time.Minute)
	raw, _ := json.Marshal(out)
	if out["status"] != "completed" || !strings.Contains(string(raw), `"returncode":3`) || !strings.Contains(string(raw), "answer") {
		t.Fatalf("answer lost: %s", raw)
	}
	if strings.Contains(string(raw), `"restart"`) {
		t.Fatalf("the command ran inside the node: %s", raw)
	}
	if n.effect() != "start end" {
		t.Fatalf("command ran %q, want exactly once to the end", n.effect())
	}
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		left, _ := filepath.Glob(filepath.Join(workers, "[^.]*"))
		if len(left) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("worker storage left behind: %v", left)
		}
	}
}
