package hub

import (
	"encoding/json"
	"strings"
	"testing"
)

// A recovered command shows what the caller wrote and never the value.
func TestQueuedMarkCommandKeepsTheCallersText(t *testing.T) {
	s := newSecretTestServer(t)
	markShellAgentForTest(s, false)
	createMarkSecretForTest(t, s, secretOwnerFingerprintValue("bearer:ctl"), "router-admin", nil, markTestValue)
	code, decoded, raw := postMarkRelay(t, s, "/mcp-relay/shell_exec", map[string]any{"target": "shell:test", "cmd": "echo <secret:router-admin>", "background": true})
	if code != 200 {
		t.Fatalf("queue failed: %d %s", code, raw)
	}
	job := queuedMarkJob(t, s, decoded)
	s.mu.Lock()
	job.ClientOperation = false // the relay route queues without a sealed input
	sealed, err := s.sealPendingShellInput(job)
	s.mu.Unlock()
	if err != nil || len(sealed) == 0 {
		t.Fatalf("seal: %d bytes, %v", len(sealed), err)
	}
	plain, err := s.openPendingValue(pendingShellNamespace, job.ID, sealed)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(plain, &fields); err != nil {
		t.Fatal(err)
	}
	if shown := string(fields["display_cmd"]); !strings.Contains(shown, "router-admin") || strings.Contains(shown, markTestValue) {
		t.Errorf("sealed display_cmd = %s", shown)
	}
	if cmd := string(fields["cmd"]); !strings.Contains(cmd, "GPTADMIN_MARK_1") || strings.Contains(cmd, markTestValue) {
		t.Errorf("sealed cmd = %s", cmd)
	}
}
