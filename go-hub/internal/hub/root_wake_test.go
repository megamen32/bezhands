package hub

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestWakeAddressIsTheChatTheClientNames(t *testing.T) {
	for want, meta := range map[string]map[string]any{
		"claude-web:session_01Mk": {"com.anthropic/session": "cse_01Mk", "claudecode/toolUseId": "t"},
		"claude-web:session_02Mk": {"com.anthropic/session": "session_02Mk"},
		"opencode:ses_d5":         {"ai.opencode/sessionID": "ses_d5"},
		"zcode:sess_1":            {"com.zcode/request-context": map[string]any{"session_id": "sess_1"}},
		"codex:01a2-7e":           {"threadId": "01a2-7e", "sessionId": "x"},
	} {
		if got := wakeAddress(meta); got != want {
			t.Errorf("%v is %q, want %q", meta, got, want)
		}
	}
	for _, meta := range []map[string]any{nil, {"openai/session": "v1/abc"}, {"com.anthropic/session": "v1/abc"}, {"com.anthropic/session": "session_a b"}, {"com.anthropic/session": 7},
		{"threadId": "x", "com.anthropic/session": "session_1"}} {
		if got := wakeAddress(meta); got != "" {
			t.Errorf("%v names %q", meta, got)
		}
	}
}

func (f *rootFixture) herder() {
	f.hub.mu.Lock()
	defer f.hub.mu.Unlock()
	f.hub.agents["shell:box"].Meta["mcp_agents"] = []any{map[string]any{"ref": wakeChild, "transport": "http", "enabled": true}}
}

func (f *rootFixture) finish(job map[string]any) {
	f.t.Helper()
	status, answer := f.http(http.DefaultClient, http.MethodPost, "/queue/box/result", strings.Repeat("x", 32), map[string]any{"id": job["id"], "returncode": 0, "stdout": "fine"})
	if status != http.StatusOK {
		f.t.Fatalf("result: HTTP %d %v", status, answer)
	}
}

// waked is the next call of the child on this machine.
func (f *rootFixture) waked() map[string]any {
	f.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if job := f.poll(); job != nil {
			call := mapValue(job["arguments"])
			if job["tool_name"] != "mcp_call" || call["ref"] != wakeChild || call["name"] != wakeTool {
				f.t.Fatalf("the machine got %v", job)
			}
			return mapValue(call["arguments"])
		}
	}
	f.t.Fatal("nobody told the chat")
	return nil
}

func TestTheChatLearnsThatItsRootCommandIsOver(t *testing.T) {
	every, together := wakeEvery, wakeTogether
	wakeEvery = 10 * time.Millisecond
	t.Cleanup(func() { wakeEvery, wakeTogether = every, together })
	f := newRootFixture(t, t.TempDir())
	f.herder()
	agent, o := f.connect("agent-one"), readyOwner(f, "window")

	refused := f.mustWait("root", agent, "session_01Mk", rootCommand("systemctl restart secret-name"))
	if status, _ := o.http(o.browser, http.MethodPost, "/admin/root/deny", "", map[string]any{"request": refused}); status != http.StatusOK {
		t.Fatalf("deny: HTTP %d", status)
	}
	told := f.waked()
	text := firstString(told, "message")
	if told["session_ref"] != "claude-web:session_01Mk" || told["mode"] != "current" || !strings.Contains(text, refused+" on box was not allowed") || strings.Contains(text, "secret-name") {
		t.Fatalf("the chat is told %v", told)
	}

	first, second := f.mustWait("one", agent, "session_01Mk", rootCommand("one")), f.mustWait("two", agent, "session_01Mk", rootCommand("two"))
	o.mustConfirm(o.allow(first, "session"))
	one, two := f.poll(), f.poll()
	f.finish(one)
	time.Sleep(50 * time.Millisecond)
	if early := f.poll(); early != nil {
		t.Fatalf("told before both commands were over: %v", early)
	}
	f.finish(two)
	if text = firstString(f.waked(), "message"); !strings.Contains(text, first) || !strings.Contains(text, second) {
		t.Fatalf("one answer of the owner is told as %q", text)
	}
}

func TestAnotherHarnessIsAskedForItsSession(t *testing.T) {
	answer := map[string]any{"structuredContent": map[string]any{"result": map[string]any{"ref": wakeChild, "result": map[string]any{"structuredContent": map[string]any{"session_ref": "session:abc"}}}}}
	if got := answerField(answer, "session_ref"); got != "session:abc" {
		t.Fatalf("the session is %q", got)
	}
	if got := answerField(map[string]any{"result": "text"}, "session_ref"); got != "" {
		t.Fatalf("the session is %q", got)
	}
}

func TestALongCommandDoesNotHoldBackTheOthers(t *testing.T) {
	every, together := wakeEvery, wakeTogether
	wakeEvery, wakeTogether = 10*time.Millisecond, 0
	t.Cleanup(func() { wakeEvery, wakeTogether = every, together })
	f := newRootFixture(t, t.TempDir())
	f.herder()
	agent, o := f.connect("agent-one"), readyOwner(f, "window")
	long, short := f.mustWait("long", agent, "session_01Mk", rootCommand("long")), f.mustWait("short", agent, "session_01Mk", rootCommand("short"))
	o.mustConfirm(o.allow(long, "session"))
	f.poll()
	job := f.poll()
	f.finish(job)
	if text := firstString(f.waked(), "message"); !strings.Contains(text, short) || strings.Contains(text, long) {
		t.Fatalf("the chat is told %q", text)
	}
}

func TestWithoutHerderNobodyIsCalled(t *testing.T) {
	every := wakeEvery
	wakeEvery = 10 * time.Millisecond
	t.Cleanup(func() { wakeEvery = every })
	f := newRootFixture(t, t.TempDir())
	agent, o := f.connect("agent-one"), readyOwner(f, "window")
	id := f.mustWait("root", agent, "session_01Mk", rootCommand("id"))
	o.http(o.browser, http.MethodPost, "/admin/root/deny", "", map[string]any{"request": id})
	time.Sleep(100 * time.Millisecond)
	if job := f.poll(); job != nil {
		t.Fatalf("the machine got %v", job)
	}
}
