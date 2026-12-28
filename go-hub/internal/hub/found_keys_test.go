package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Made-up keys of real shapes. They are put together here so that no scanner
// takes this file for a leak.
const (
	randomPart  = "Zk3vQ8mT1xRb7Lw5NcJ2hYp9Gd4SfUe6AaOiKqWt"
	randomUpper = "Q7ZK3MWX9RTL2VNB"
	randomHex   = "9f3ac17be04d5826f1b7c93ad20e648b"
	foundPEM    = "-----BEGIN OPENSSH " + "PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjEAAAAABG5vbmUAAAAEbm9uZQAAAAAAAAABAAAAMwAAAAtz\nc2gtZWQyNTUxOQAAACBqT7xR2wLk9VnMp4ZyHs8QdCfE1uJgXoWbNaY5t3KrIgAA\nAJi0Vh2XtF==\n-----END OPENSSH " + "PRIVATE KEY-----"
)

var realShapes = map[string]string{
	"api-key":           "sk-" + randomPart,
	"anthropic-key":     "sk-" + "ant-api03-" + randomPart + "_x-" + randomPart,
	"openai-key":        "sk-" + "proj-" + randomPart + randomPart,
	"openrouter-key":    "sk-" + "or-v1-" + randomHex + randomHex,
	"github-token":      "gh" + "p_" + randomPart[:36],
	"gitlab-token":      "glpat" + "-" + randomPart[:20],
	"huggingface-token": "hf" + "_" + randomPart[:34],
	"slack-token":       "xoxb" + "-7391648205-" + randomPart[:24],
	"aws-key":           "AKIA" + randomUpper,
	"google-key":        "AIza" + randomPart[:35],
	"telegram-token":    "7391648205:AA" + randomPart[:33],
	"stripe-key":        "sk" + "_live_" + randomPart[:24],
	"twilio-key":        "SK" + randomHex,
	"jwt":               "eyJ" + "hbGciOiJIUzI1NiJ9.eyJ" + "zdWIiOiJhbGljZSJ9." + randomPart,
	"private-key":       foundPEM,
}

func markKindForTest(kind, _ string) string { return "[" + kind + "]" }

func TestHideFoundKeysKnowsTheShapes(t *testing.T) {
	for kind, key := range realShapes {
		for name, line := range map[string][2]string{
			"alone":         {"", ""},
			"in a config":   {`api_key = "`, `" # main`},
			"in env":        {"KEY=", "\nNEXT=1"},
			"after a comma": {"a,", ",b"},
			"in JSON text":  {`{"stdout":"first\n`, `\nlast"}`},
		} {
			text := line[0] + key + line[1]
			if name == "in JSON text" {
				text = line[0] + strings.ReplaceAll(key, "\n", `\n`) + line[1]
			}
			if got, want := hideFoundKeys(text, markKindForTest), line[0]+"["+kind+"]"+line[1]; got != want {
				t.Errorf("%s %s: %.120q", kind, name, got)
			}
		}
	}
	opaque := "Bearer " + randomPart + "="
	if got := hideFoundKeys(`Authorization = "`+opaque+`"`, markKindForTest); got != `Authorization = "Bearer [bearer-token]"` {
		t.Errorf("bearer: %q", got)
	}
}

func TestHideFoundKeysLeavesTheRest(t *testing.T) {
	for name, text := range map[string]string{
		"commit":             "4b105cb7f3ac17be04d5826f1b7c93ad20e648b1 Merge PR 95",
		"sha256":             "sha256:" + randomHex + randomHex,
		"uuid":               "3cdebbdb-d478-434b-98e5-b52c002aae05",
		"public key":         "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIGpPvFHbAuT1WcynhnIezxB0J8TW4mBehZs1pjm3cqsi me@host",
		"public PEM":         "-----BEGIN PUBLIC KEY-----\nMCowBQYDK2VwAyEAGb9ECWmEzf6FQbrBZ9w7lshQhqowtrbLDFw4rXAxZuE=\n-----END PUBLIC KEY-----",
		"certificate":        "-----BEGIN CERTIFICATE-----\nMIIBszCCAVmgAwIBAgIUQ8Zk3vQ8mT1xRb7Lw5NcJ2hYp9GdMAoGCCqGSM49BAMC\n-----END CERTIFICATE-----",
		"PEM header in code": `if strings.Contains(text, "-----BEGIN ` + `PRIVATE KEY-----") { return }`,
		"documentation":      "export OPENAI_API_KEY=sk-" + strings.Repeat("x", 40),
		"AWS sample":         "AKIA" + "IOSFODNN7EXAMPLE",
		"placeholder":        "Authorization: Bearer YOUR_ACCESS_TOKEN_GOES_HERE_1",
		"variable":           "curl -H \"Authorization: Bearer $GITHUB_TOKEN_FOR_CI_2026\"",
		"css and paths":      "class=\"task-" + strings.ToLower(randomPart) + " mask-image\" /disk-" + randomPart,
		"identifier":         "sk-" + "loadingspinnercontainerelement",
		"time and id":        "1798423106:" + randomHex,
		"saved mark":         "Bearer <secret:agent-herder-mcp-token>",
		"longer than shape":  "AKIA" + randomUpper + "TAIL",
	} {
		if got := hideFoundKeys(text, markKindForTest); got != text {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestPrivateKeyKeepsItsLines(t *testing.T) {
	var kept string
	hideFoundKeys(`{"out":"`+strings.ReplaceAll(foundPEM, "\n", `\n`)+`"}`, func(_, value string) string { kept = value; return "x" })
	if kept != foundPEM {
		t.Errorf("%q", kept)
	}
}

func TestKeepFoundKey(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	n := 0
	name := func(kind string) string { n++; return kind + strings.Repeat("i", n) }
	list, first, save := keepFoundKey(nil, "a", "k", "v1", now, name)
	if !save || first != "ki" {
		t.Fatalf("%q %v", first, save)
	}
	if again, got, save := keepFoundKey(list, "a", "k", "v1", now, name); got != first || save || len(again) != 1 {
		t.Errorf("the same key got %q, %d items, save %v", got, len(again), save)
	}
	if _, other, _ := keepFoundKey(list, "b", "k", "v1", now, name); other == first {
		t.Error("two connections share a mark")
	}
	if later, _, _ := keepFoundKey(list, "a", "k", "v2", now.Add(foundKeyLife+time.Hour), name); len(later) != 1 || later[0].Value != "v2" {
		t.Errorf("an unused key stays: %d", len(later))
	}
	full := make([]foundKey, foundKeyLimit)
	for i := range full {
		full[i] = foundKey{Owner: "a", Value: string(rune('A' + i)), Used: now.Unix() - int64(i)}
	}
	if out, _, _ := keepFoundKey(full, "a", "k", "new", now, name); len(out) != foundKeyLimit || out[len(out)-1].Value != "new" || out[0].Used != now.Unix()-foundKeyLimit+2 {
		t.Errorf("%d items, oldest %d", len(out), now.Unix()-out[0].Used)
	}
}

// showForTest finishes a command with this output and reads it as the caller.
func showForTest(t *testing.T, s *Server, id, token string, result map[string]any) string {
	t.Helper()
	now := float64(time.Now().Unix())
	s.mu.Lock()
	s.shellJobs[id] = &shellJob{ID: id, Server: "test", ToolName: "shell_exec", Status: "completed", CreatedAt: now, DoneAt: now, Result: result}
	s.mu.Unlock()
	req := httptest.NewRequest(http.MethodGet, "/mcp-relay/job/"+id, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return unescapeMarks(rec.Body.String())
}

// The whole way: an agent reads a config with a key nobody saved, sees a mark,
// and uses it in a command, in stdin and in a longer env value.
func TestAKeyInOutputBecomesAMarkThatWorks(t *testing.T) {
	s := newSecretTestServer(t)
	markShellAgentForTest(s, false)
	markShellBuildForTest(s, 1074)
	key := realShapes["api-key"]
	config := "[llm]\nkey = \"" + key + "\"\n"
	shown := showForTest(t, s, "read", "ctl", map[string]any{"stdout": config})
	mark := foundMarkPattern.FindString(shown)
	if mark == "" || strings.Contains(shown, key) {
		t.Fatalf("the key is not hidden: %s", shown)
	}
	if again := showForTest(t, s, "again", "ctl", map[string]any{"stdout": key}); !strings.Contains(again, mark) {
		t.Errorf("the second reading shows another mark: %s", again)
	}

	run := func(args map[string]any) (*shellJob, int, string) {
		code, decoded, raw := postMarkRelay(t, s, "/mcp-relay/call", map[string]any{"target": "shell:test", "tool": "shell_exec", "arguments": args, "background": true})
		if strings.Contains(raw, key) {
			t.Fatalf("the answer shows the key: %s", raw)
		}
		if code != http.StatusOK {
			return nil, code, unescapeMarks(raw)
		}
		return queuedMarkJob(t, s, decoded), code, unescapeMarks(raw)
	}
	job, _, raw := run(map[string]any{"cmd": `curl -H "Authorization: Bearer ` + mark + `" https://api.example.test/v1/models`})
	if job == nil || job.Env["GPTADMIN_MARK_1"] != key || strings.Contains(job.Cmd, key) {
		t.Fatalf("the mark does not work in a command: %s", raw)
	}
	edited := strings.Replace(config, key, mark, 1) + "model = \"small\"\n"
	job, _, raw = run(map[string]any{"argv": []any{"tee", "config.toml"}, "stdin": edited, "env": map[string]any{"COPY": edited}})
	if job == nil {
		t.Fatal(raw)
	}
	want := strings.Replace(edited, mark, key, 1)
	if sent, _ := job.Arguments["stdin"].(string); sent != want || job.Env["COPY"] != want {
		t.Errorf("the file would lose its key: stdin %q", sent)
	}
	if strings.Contains(raw, "left as text") {
		t.Errorf("a note says the mark stayed: %s", raw)
	}
	if view, _ := json.Marshal(shellArgumentsForView(job)); strings.Contains(string(view), key) {
		t.Errorf("the job shows the key: %s", view)
	}
	if kept, _ := json.Marshal(s.callJournalBlock(job)); strings.Contains(string(kept), key) {
		t.Errorf("the executor would write the key down: %s", kept)
	}
	if echo := showForTest(t, s, "echo", "ctl", map[string]any{"stdout": key}); !strings.Contains(echo, mark) {
		t.Errorf("after use: %s", echo)
	}

	_, code, raw := run(map[string]any{"cmd": "cat > config.toml <<'E'\n" + edited + "E"})
	if code != http.StatusForbidden || !strings.Contains(raw, "here-document still has "+mark) {
		t.Errorf("a file with a mark in place of the key: %d %s", code, raw)
	}
	_, code, raw = run(map[string]any{"cmd": "echo <secret:found-api-key-0123456789>"})
	if code != http.StatusForbidden || !strings.Contains(raw, "Read that place again") {
		t.Errorf("a mark that is gone: %d %s", code, raw)
	}

	if err := s.loadFoundKeys(); err != nil {
		t.Fatal(err)
	}
	if value, ok := s.foundKeyValue(secretOwnerFingerprintValue("bearer:ctl"), foundMarkPattern.FindStringSubmatch(mark)[1]); !ok || value != key {
		t.Error("the mark does not outlive a restart")
	}
	if _, ok := s.foundKeyValue("someone else", foundMarkPattern.FindStringSubmatch(mark)[1]); ok {
		t.Error("another connection can use the mark")
	}
}

// A tool of a child MCP that writes a file gets the key back inside the text.
func TestAChildToolGetsTheFoundKeyBack(t *testing.T) {
	_, member, caller := browserSecretNodes(t)
	key := realShapes["github-token"]
	shown, _ := json.Marshal(member.maskOutput(caller, map[string]any{"text": "token: " + key}, false))
	mark := foundMarkPattern.FindString(unescapeMarks(string(shown)))
	if mark == "" || strings.Contains(string(shown), key) {
		t.Fatalf("not hidden: %s", shown)
	}
	result, _ := member.executeMCPTool(caller, notesTestChild, "open", map[string]any{"path": "config.yml", "content": "token: " + mark + "\nuser: me\n"}, true, time.Second, "")
	if sent := childCallArguments(t, member, result); sent["content"] != "token: "+key+"\nuser: me\n" {
		t.Error("the file would lose its key")
	}
	if answer, _ := json.Marshal(result); strings.Contains(string(answer), key) {
		t.Error("the answer shows the key")
	}
	letter := "the config still has " + mark
	result, _ = member.executeMCPTool(caller, notesTestChild, "open", map[string]any{"to": "all", "text": letter}, true, time.Second, "")
	if sent := childCallArguments(t, member, result); sent["text"] != letter {
		t.Error("a letter that names the mark would carry the key")
	}
	if notes, _ := json.Marshal(result["secret_notes"]); !strings.Contains(unescapeMarks(string(notes)), mark+" stayed text") {
		t.Errorf("nothing says that the mark stayed: %s", notes)
	}
	result, _ = member.executeMCPTool(caller, notesTestChild, "open", map[string]any{"token": mark}, true, time.Second, "")
	if sent := childCallArguments(t, member, result); sent["token"] != key {
		t.Error("an argument that is only the mark does not get the key")
	}
}

// A mark that is in use stays after a restart, however long ago it was made.
func TestUseOfAFoundKeyIsKept(t *testing.T) {
	s := newSecretTestServer(t)
	name := foundMarkPattern.FindStringSubmatch(s.foundKeyMark("me", "api-key", realShapes["api-key"]))[1]
	old := time.Now().Add(-29 * 24 * time.Hour).Unix()
	s.foundKeys.items[0].Used = old
	if err := s.saveFoundKeys(); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.foundKeyValue("me", name); !ok {
		t.Fatal("gone before its time")
	}
	s.foundKeys.items = nil
	if err := s.loadFoundKeys(); err != nil {
		t.Fatal(err)
	}
	if s.foundKeys.items[0].Used == old {
		t.Error("the file does not know that the key was used")
	}
}
