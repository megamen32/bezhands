package hub

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRefusedVisible(t *testing.T) {
	start := time.Now().UTC().Truncate(time.Second)
	var minutes atomic.Int64
	s := membershipWriterWithClock(t, "writer-node", func() time.Time { return start.Add(time.Duration(minutes.Load()) * time.Minute) })
	const target = "shell:member-a"
	key := strings.Repeat("cd", 32)
	if membershipJoin(t, s, membershipIssueGrant(t, s, target), strings.Repeat("ab", 16), key, target, "http://127.0.0.1:19001")["__status"] != 200 {
		t.Fatal("join")
	}
	s.mu.Lock()
	s.agents[target] = &Agent{AgentID: target, Name: "member-a", Kind: "virtual_shell", Status: "offline", Meta: map[string]any{"approved": true, "server_id": "original"}}
	s.mu.Unlock()
	check := func(want bool) {
		t.Helper()
		b := membershipHTTP(s, "POST", "/mcp", "fixture-owner", []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"discover","arguments":{"query":"member-a"}}}`))
		for _, wire := range []string{b.Body.String(), membershipHTTP(s, "GET", "/admin/api/machines", "fixture-owner", nil).Body.String()} {
			if !strings.Contains(wire, target) || strings.Contains(wire, "untrusted-input") {
				t.Fatalf("invalid response %.400s", wire)
			}
			for _, field := range []string{"отказано", start.Format(time.RFC3339), "Проверьте", "личность"} {
				if strings.Contains(wire, field) != want {
					t.Fatalf("expected %s=%v %.500s", field, want, wire)
				}
			}
		}
	}
	beat := func(body string, status int) {
		t.Helper()
		if res := membershipHTTP(s, "POST", "/admin/api/nodes/heartbeat", key, []byte(body)); res.Code != status {
			t.Fatal(res.Code, res.Body.String())
		}
	}
	for i := int64(0); i <= 10; i++ {
		minutes.Store(i)
		beat(`{"state":"joining","local_id":"untrusted-input","local_name":"shell:wrong"}`, 403)
		if i == 9 {
			check(false)
		}
	}
	check(true)
	beat(`{"state":"joining"}`, 200)
	check(false)
}
