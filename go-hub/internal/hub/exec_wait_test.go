package hub

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"testing"
)

func TestExecWaitMCP(t *testing.T) {
	shortenCodeModeCallWait(t)
	host := startCodeModeShellHost(t, func(tool string, args map[string]any) (any, error) {
		if tool == "shell_exec" && args["cmd"] == "sleep 2" {
			err := exec.Command("sleep", "2").Run()
			return codeModeShellResult(map[string]any{"returncode": 0, "stdout": "slept two", "stderr": ""}), err
		}
		if tool != "shell_exec" || args["cmd"] != "sleep 8" {
			return nil, fmt.Errorf("unexpected %v", args)
		}
		err := exec.Command("sleep", "8").Run()
		return codeModeShellResult(map[string]any{"returncode": 0, "stdout": "slept eight", "stderr": ""}), err
	})
	var next map[string]any
	for _, ms := range []int{3000, 20000} {
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"exec","arguments":{"code":"return await mcp.call('shell:fixture','shell_exec',{cmd:'sleep 8'});","timeout_ms":%d}}}`, ms)
		w := peerTestMCPCall(host.server, body, "ctl")
		raw := w.Body.String()
		t.Logf("%d: %d bytes", ms, len(raw))
		if ms == 3000 {
			var reply map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
				t.Fatal(err)
			}
			result := mapValue(mapValue(mapValue(reply["result"])["structuredContent"])["result"])
			next = mapValue(result["next_call"])
			if result["status"] != "running" || len(result) != 2 || strings.Count(raw, "taskId") != 1 || strings.Count(raw, "mcp.tasks.wait") != 1 {
				t.Error(raw)
			}
		} else if !strings.Contains(raw, "slept eight") {
			t.Errorf("%s", raw)
		}
	}
	body := string(mustJSON(t, map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": next}))
	readback := peerTestMCPCall(host.server, body, "ctl")
	if !strings.Contains(readback.Body.String(), "slept eight") || host.agent.callCount() != 2 {
		t.Error(readback.Body.String())
	}
	w := peerTestMCPCall(host.server, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"exec","arguments":{"code":"return await mcp.call('shell:fixture','shell_exec',{cmd:'sleep 2',timeout:5});"}}}`, "ctl")
	if !strings.Contains(w.Body.String(), "slept two") {
		t.Error(w.Body.String())
	}
}
