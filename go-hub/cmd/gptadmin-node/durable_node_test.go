//go:build linux || darwin || windows

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

type restartableNode struct {
	t       *testing.T
	program string
	root    string
	origin  string
	env     []string
	cmd     *exec.Cmd
	group   nodeGroup
}

func (n *restartableNode) request(path string, body any) (int, map[string]any) {
	n.t.Helper()
	method, reader := http.MethodGet, io.Reader(nil)
	if body != nil {
		raw, _ := json.Marshal(body)
		method, reader = http.MethodPost, bytes.NewReader(raw)
	}
	r, _ := http.NewRequest(method, n.origin+path, reader)
	r.Header.Set("Authorization", "Bearer fixture-ctl")
	r.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(r)
	if err != nil {
		return 0, nil
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func (n *restartableNode) start() {
	n.t.Helper()
	logFile, err := os.OpenFile(filepath.Join(n.root, "node.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		n.t.Fatal(err)
	}
	defer logFile.Close()
	n.cmd = exec.Command(n.program)
	n.cmd.Env, n.cmd.Dir, n.cmd.Stdout, n.cmd.Stderr = n.env, n.root, logFile, logFile
	n.launch()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		_, out := n.request("/servers", nil)
		if raw, _ := json.Marshal(out["servers"]); strings.Contains(string(raw), `"online"`) {
			return
		}
	}
	raw, _ := os.ReadFile(filepath.Join(n.root, "node.log"))
	n.t.Fatalf("node did not become ready: %s", raw)
}

func startRestartableNode(t *testing.T, extra ...string) *restartableNode {
	t.Helper()
	root := t.TempDir()
	program := filepath.Join(root, "gptadmin-node"+executableSuffix)
	if out, err := exec.Command("go", "build", "-ldflags", "-X github.com/megamen32/gptadmin/go-shellmcp/internal/server.BuildVersion=1278", "-o", program, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	n := &restartableNode{t: t, program: program, root: root, origin: fmt.Sprintf("http://127.0.0.1:%d", port)}
	n.env = append(append(baseNodeEnv(), "PATH="+os.Getenv("PATH"), "HOME="+root, "GPTADMIN_CONFIG_DIR="+filepath.Join(root, "cfg"),
		"GPTADMIN_HUB_HOST=127.0.0.1", fmt.Sprintf("GPTADMIN_HUB_PORT=%d", port), "PUBLIC_ORIGIN="+n.origin,
		"CTL_TOKEN=fixture-ctl", "SHELL_TOKEN=fixture-shell", "ADMIN_PASSWORD=fixture-admin", "SHELL_NAME=fixture",
		"GPTADMIN_ENV_FILE="+filepath.Join(root, "none"), "GPTADMIN_MESH_MODE=off", "SHELL_DEFAULT_CWD="+root,
		"QUEUE_LONG_POLL_TIMEOUT_S=2", "SHELLMCP_QUEUE_RETRY_S=1"), extra...)
	if os.Geteuid() == 0 {
		n.env = append(n.env, "SHELL_DEFAULT_USER=root")
	}
	n.start()
	t.Cleanup(n.shutdown)
	return n
}

func (n *restartableNode) submit(command string, stdin ...string) string {
	n.t.Helper()
	args := map[string]any{"cmd": command, "timeout": 120}
	if len(stdin) > 0 {
		args["stdin"] = stdin[0]
	}
	body := map[string]any{"target": "shell:fixture", "tool": "shell_exec", "background": true, "args": args}
	status, out := n.request("/mcp-relay/call", body)
	if status == http.StatusPreconditionRequired {
		raw, _ := json.Marshal(out)
		if match := regexp.MustCompile(`"context":"([^"]+)"`).FindSubmatch(raw); match != nil {
			body["context"] = string(match[1])
			status, out = n.request("/mcp-relay/call", body)
		}
	}
	id, _ := out["job_id"].(string)
	if id == "" {
		n.t.Fatalf("command was not accepted: %d %v", status, out)
	}
	return id
}

func (n *restartableNode) finished(job string) map[string]any {
	n.t.Helper()
	return n.finishedWithin(job, 30*time.Second)
}

func (n *restartableNode) finishedWithin(job string, wait time.Duration) map[string]any {
	n.t.Helper()
	var out map[string]any
	for deadline := time.Now().Add(wait); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		_, out = n.request("/mcp-relay/job/"+job, nil)
		if status := out["status"]; status == "completed" || status == "failed" || status == "cancelled" {
			return out
		}
	}
	n.t.Fatalf("no answer after the restart: %v", out)
	return nil
}

func (n *restartableNode) effect() string {
	raw, _ := os.ReadFile(filepath.Join(n.root, "effect"))
	return strings.Join(strings.Fields(string(raw)), " ")
}

func (n *restartableNode) awaitEffect(want string) {
	n.t.Helper()
	for deadline := time.Now().Add(15 * time.Second); n.effect() != want; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			n.t.Fatalf("effect %q, want %q", n.effect(), want)
		}
	}
}
