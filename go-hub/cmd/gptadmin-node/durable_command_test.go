//go:build linux || darwin

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const interruptedCommand = "echo start >> effect; sleep 3; echo end >> effect; echo answer; exit 3"

func TestCommandAnswerSurvivesNodeRestart(t *testing.T) {
	for _, signal := range []syscall.Signal{syscall.SIGKILL, syscall.SIGTERM} {
		t.Run(signal.String(), func(t *testing.T) {
			t.Parallel()
			n := startRestartableNode(t)
			job := n.submit(interruptedCommand)
			n.awaitEffect("start")
			n.stop(signal)
			n.start()
			out := n.finished(job)
			raw, _ := json.Marshal(out)
			if out["status"] != "completed" || !strings.Contains(string(raw), `"returncode":3`) || !strings.Contains(string(raw), "answer") {
				t.Fatalf("answer lost: %s", raw)
			}
			if n.effect() != "start end" {
				t.Fatalf("command ran %q, want exactly once to the end", n.effect())
			}
			// The finished command leaves no storage behind.
			workers := filepath.Join(n.root, "cfg", "shellmcp-workers")
			for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(200 * time.Millisecond) {
				left, _ := filepath.Glob(filepath.Join(workers, "[^.]*"))
				if len(left) == 0 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("worker storage left behind: %v", left)
				}
			}
		})
	}
}

// With its own process gone too, the outcome cannot be known. It must say so
// instead of failing forever, and the command must not start again.
func TestCommandKilledWithItsProcessIsUnknown(t *testing.T) {
	t.Parallel()
	n := startRestartableNode(t)
	job := n.submit(interruptedCommand)
	n.awaitEffect("start")
	n.stop(syscall.SIGKILL)
	n.killWorkers()
	n.start()
	raw, _ := json.Marshal(n.finished(job))
	if !strings.Contains(string(raw), "task_outcome_unknown") {
		t.Fatalf("interrupted command was not reported as unknown: %s", raw)
	}
	time.Sleep(3 * time.Second)
	// The orphaned shell may still reach its end; a second start may not appear.
	if strings.Count(n.effect(), "start") != 1 {
		t.Fatalf("interrupted command ran again: %q", n.effect())
	}
}

// killWorkers ends the separate command processes of this node only.
func (n *restartableNode) killWorkers() {
	n.t.Helper()
	out, err := exec.Command("ps", "-axww", "-o", "pid=,command=").Output()
	if err != nil {
		n.t.Fatal(err)
	}
	killed := 0
	for _, line := range strings.Split(string(out), "\n") {
		pid, command, _ := strings.Cut(strings.TrimSpace(line), " ")
		if id, err := strconv.Atoi(pid); err == nil && strings.HasPrefix(strings.TrimSpace(command), n.program+" --internal-detached-operation") {
			_ = syscall.Kill(id, syscall.SIGKILL)
			killed++
		}
	}
	if killed == 0 {
		n.t.Fatalf("no separate command process found: %s", out)
	}
}

// The separate process receives the whole admitted stdin, and the command with
// it does not start again after the restart.
func TestLargeStdinSurvivesNodeRestart(t *testing.T) {
	t.Parallel()
	n := startRestartableNode(t)
	job := n.submit("echo start >> effect; sleep 3; wc -c; echo end >> effect", strings.Repeat("<", 1<<20))
	n.awaitEffect("start")
	n.stop(syscall.SIGKILL)
	n.start()
	out := n.finished(job)
	raw, _ := json.Marshal(out)
	if out["status"] != "completed" || !strings.Contains(string(raw), "1048576") {
		t.Fatalf("answer lost: %.600s", raw)
	}
	if n.effect() != "start end" {
		t.Fatalf("command ran %q, want exactly once to the end", n.effect())
	}
}

// The separate process may not cost a byte of output: a long one is kept whole,
// as without that process, whether or not the node restarts under the command.
func TestLongOutputIsKeptWhole(t *testing.T) {
	t.Parallel()
	const lines = 700_000
	var whole bytes.Buffer
	for i := 1; i <= lines; i++ {
		fmt.Fprintf(&whole, "%015d\n", i)
	}
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%v", restart), func(t *testing.T) {
			t.Parallel()
			n := startRestartableNode(t)
			job := n.submit(fmt.Sprintf(`echo start >> effect; awk 'BEGIN { for (i = 1; i <= %d; i++) printf "%%015d\n", i }'; echo tail >&2; sleep 3; echo end >> effect`, lines))
			n.awaitEffect("start")
			if restart {
				n.stop(syscall.SIGKILL)
				n.start()
			}
			out := n.finished(job)
			raw, _ := json.Marshal(out)
			if inner, ok := out["result"].(map[string]any); ok {
				out["stdout"], out["stderr"], out["stdout_path"] = inner["stdout"], inner["stderr"], inner["stdout_path"]
			}
			path, _ := out["stdout_path"].(string)
			if out["status"] != "completed" || path == "" {
				t.Fatalf("long output lost: %.600s", raw)
			}
			kept, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(kept, whole.Bytes()) {
				t.Fatalf("kept %d of %d bytes: %v", len(kept), whole.Len(), err)
			}
			shown, _ := out["stdout"].(string)
			if len(shown) < 4096 || !strings.Contains(whole.String()[whole.Len()-(64<<10):], shown) || out["stderr"] != "tail\n" {
				t.Fatalf("answer without its tail: %.300q %q", shown, out["stderr"])
			}
			if n.effect() != "start end" {
				t.Fatalf("command ran %q, want exactly once to the end", n.effect())
			}
		})
	}
}

func (n *restartableNode) drain(action string) map[string]any {
	n.t.Helper()
	status, out := n.request("/admin/api/node/drain", map[string]any{"action": action})
	if status != http.StatusOK {
		n.t.Fatalf("drain %s: %d %v", action, status, out)
	}
	return out
}

// An update drains the node before it stops it. A long command must not hold
// that, neither under the node that started it nor under the next one.
func TestUpdateDoesNotWaitForACommand(t *testing.T) {
	t.Parallel()
	n := startRestartableNode(t)
	job := n.submit("echo start >> effect; while [ ! -e finish ]; do sleep .2; done; echo end >> effect; echo answer; exit 3")
	n.awaitEffect("start")
	for round := range 2 {
		out := n.drain("begin")
		for deadline := time.Now().Add(15 * time.Second); out["ready_to_stop"] != true; out = n.drain("status") {
			if time.Now().After(deadline) {
				t.Fatalf("the running command holds the update %d: %v", round, out)
			}
			time.Sleep(100 * time.Millisecond)
		}
		n.stop(syscall.SIGTERM)
		n.start()
	}
	if n.effect() != "start" {
		t.Fatalf("command did not go on alone: %q", n.effect())
	}
	if err := os.WriteFile(filepath.Join(n.root, "finish"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(n.finished(job))
	if !strings.Contains(string(raw), `"returncode":3`) || !strings.Contains(string(raw), "answer") || n.effect() != "start end" {
		t.Fatalf("answer lost or command repeated: %q %s", n.effect(), raw)
	}
}

// The restarted node learns of the command from its executor only. Cancelling
// must still reach it, from a script and from the admin page.
func TestCommandCanBeCancelledAfterARestart(t *testing.T) {
	for _, way := range []string{"script", "admin"} {
		t.Run(way, func(t *testing.T) {
			t.Parallel()
			n := startRestartableNode(t)
			job := n.submit("echo start >> effect; sleep 30; echo end >> effect")
			n.awaitEffect("start")
			n.stop(syscall.SIGTERM)
			n.start()
			if way == "script" {
				n.script(fmt.Sprintf("return await mcp.tasks.cancel(%q)", job))
			} else if status, out := n.request("/admin/api/tasks/"+job+"/cancel", map[string]any{"confirm": true, "expected_revision": n.revision(job)}); status/100 != 2 {
				t.Fatalf("cancel refused: %d %v", status, out)
			}
			begin := time.Now()
			if out := n.finished(job); out["status"] != "cancelled" {
				t.Fatalf("not cancelled: %v", out)
			}
			workers := filepath.Join(n.root, "cfg", "shellmcp-workers")
			for {
				left, _ := filepath.Glob(filepath.Join(workers, "[^.]*"))
				if len(left) == 0 {
					break
				}
				if time.Since(begin) > 25*time.Second {
					t.Fatalf("the cancelled command is still there: %v", left)
				}
				time.Sleep(200 * time.Millisecond)
			}
			if n.effect() != "start" {
				t.Fatalf("effect %q", n.effect())
			}
		})
	}
}

func (n *restartableNode) revision(job string) any {
	n.t.Helper()
	_, out := n.request("/admin/api/jobs?view=compact&task_id="+url.QueryEscape(job), nil)
	rows, _ := out["tasks"].([]any)
	if len(rows) != 1 {
		n.t.Fatalf("the task is not listed: %v", out)
	}
	task := rows[0].(map[string]any)
	if cancel, _ := task["cancel"].(map[string]any); cancel["supported"] != true {
		n.t.Fatalf("the task offers no cancel: %v", task)
	}
	return task["revision"]
}

func (n *restartableNode) script(code string) {
	n.t.Helper()
	args := map[string]any{"code": code}
	for range 2 {
		status, out := n.request("/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "exec", "arguments": args}})
		raw, _ := json.Marshal(out)
		if match := regexp.MustCompile(`"context":"([^"]+)"`).FindSubmatch(raw); match != nil && strings.Contains(string(raw), "instructions_required") {
			args["context"] = string(match[1])
			continue
		}
		if result, _ := out["result"].(map[string]any); status != http.StatusOK || result == nil || result["isError"] == true {
			n.t.Fatalf("script failed: %d %s", status, raw)
		}
		return
	}
	n.t.Fatal("instructions were not accepted")
}

// One separate process that cannot start leaves only its own command inside
// the node, and that answer says so. The very next command is protected again.
func TestOneFailedWorkerStartKeepsTheNextCommandSafe(t *testing.T) {
	t.Parallel()
	n := startRestartableNode(t)
	// The running node keeps its image; only a new process cannot start.
	if err := os.Chmod(n.program, 0o600); err != nil {
		t.Fatal(err)
	}
	inside := n.finished(n.submit("echo inside"))
	if err := os.Chmod(n.program, 0o755); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(inside)
	if inside["status"] != "completed" || !strings.Contains(string(raw), "inside") || !strings.Contains(string(raw), `"restart":"ran inside the executor`) {
		t.Fatalf("the command inside the node does not say it would not survive a restart: %s", raw)
	}
	job := n.submit(interruptedCommand)
	n.awaitEffect("start")
	n.stop(syscall.SIGKILL)
	n.start()
	out := n.finished(job)
	raw, _ = json.Marshal(out)
	if out["status"] != "completed" || !strings.Contains(string(raw), `"returncode":3`) || !strings.Contains(string(raw), "answer") {
		t.Fatalf("the next command did not survive the restart: %s", raw)
	}
	if strings.Contains(string(raw), `"restart"`) || n.effect() != "start end" {
		t.Fatalf("the next command ran inside the node or twice: %q %s", n.effect(), raw)
	}
}
