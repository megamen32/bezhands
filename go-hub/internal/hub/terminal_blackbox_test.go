package hub

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A live terminal is used the way a person and an agent use it: through the
// Hub, against a real executor process, with no access to its internals.
func TestLiveTerminalThroughTheHub(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture drives vim, top and stty in a POSIX shell")
	}
	for _, program := range []string{"vim", "top", "stty", "sh"} {
		if _, err := exec.LookPath(program); err != nil {
			t.Skipf("the fixture needs %s", program)
		}
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "shellmcp-go")
	if out, err := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-buildvcs=false", "-o", bin, "github.com/megamen32/gptadmin/go-shellmcp/cmd/shellmcp-go").CombinedOutput(); err != nil {
		t.Fatalf("build executor: %v %s", err, out)
	}
	s := decoyTestServer(t)
	defer func() { _ = s.Close() }()
	s.mu.Lock()
	jobsBefore := len(s.shellJobs)
	s.mu.Unlock()
	web := httptest.NewServer(s.Handler())
	defer web.Close()

	// The executor talks to the Hub through a link the test can cut.
	var cut atomic.Bool
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cut.Load() {
			if hijacker, ok := w.(http.Hijacker); ok {
				if conn, _, err := hijacker.Hijack(); err == nil {
					_ = conn.Close()
					return
				}
			}
			http.Error(w, "link is cut", http.StatusBadGateway)
			return
		}
		out := r.Clone(r.Context())
		out.RequestURI = ""
		out.URL.Scheme, out.URL.Host = "http", strings.TrimPrefix(web.URL, "http://")
		resp, err := http.DefaultTransport.RoundTrip(out)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for key, values := range resp.Header {
			for _, value := range values {
				w.Header().Add(key, value)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer front.Close()

	journalDir := filepath.Join(dir, "calls")
	log, err := os.Create(filepath.Join(dir, "executor.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	executor := exec.Command(bin)
	executor.Dir = dir
	executor.Stdout, executor.Stderr = log, log
	executor.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "HUB_URL=" + front.URL, "SHELL_TOKEN=shell",
		"SHELL_NAME=test", "SHELL_QUEUE=1", "SHELL_MODE=long_poll", "POLL_INTERVAL_S=1", "QUEUE_LONG_POLL_TIMEOUT_S=1", "HB_INTERVAL_S=1",
		"SHELL_DEFAULT_CWD=" + dir, "SHELL_IDENTITY_DIR=" + filepath.Join(dir, "identity"), "SHELL_SPILL_DIR=" + filepath.Join(dir, "spill"),
		"SHELL_SPOOL_DIR=" + filepath.Join(dir, "spool"), "SHELL_OUTBOX_DIR=" + filepath.Join(dir, "outbox"), "SHELLMCP_AUDIT_LOG=" + filepath.Join(dir, "audit.jsonl"),
		"SHELLMCP_CALL_JOURNAL_DIR=" + journalDir, "SHELLMCP_CALL_JOURNAL=1"}
	if err := executor.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = executor.Process.Kill(); _ = executor.Wait() }()

	token, _ := vaultClient(t, s, "synthetic")
	w := accessProfileTestRequest(t, s, "PUT", "/admin/api/access-profiles/noshell", map[string]any{"id": "noshell", "name": "noshell", "access_mode": "full",
		"approval_mode": approvalModeUnrestricted, "allowed_targets": []string{"hub", "shell:test"}, "allowed_tools": []string{"system_inspect"}}, map[string]string{"If-Match": "*"})
	if w.Code != 200 {
		t.Fatalf("profile noshell: %d %s", w.Code, w.Body.String())
	}
	reader, _, err := s.issueManagedMCPTokenWithMode("reader", 7, s.cfg.PublicOrigin, s.cfg.MCPResource, "full", "noshell", "client")
	if err != nil {
		t.Fatal(err)
	}

	call := func(ctx context.Context, bearer, tool string, args map[string]any) (int, map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"target": "shell:test", "tool": tool, "arguments": args})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, web.URL+"/mcp-relay/call", bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+bearer)
		req.Header.Set("Content-Type", "application/json")
		resp, err := (&http.Client{Timeout: 90 * time.Second}).Do(req)
		if err != nil {
			return 0, map[string]any{"transport_error": err.Error()}
		}
		defer resp.Body.Close()
		answer, _ := io.ReadAll(resp.Body)
		var body map[string]any
		_ = json.Unmarshal(answer, &body)
		return resp.StatusCode, body
	}
	ok := func(tool string, args map[string]any) map[string]any {
		t.Helper()
		status, body := call(context.Background(), token, tool, args)
		if status != 200 || firstString(body, "status") != "completed" {
			t.Fatalf("%s: status=%d body=%v", tool, status, body)
		}
		response, _ := body["response"].(map[string]any)
		if response == nil {
			t.Fatalf("%s: no response in %v", tool, body)
		}
		return response
	}
	number := func(v any) int64 {
		switch n := v.(type) {
		case float64:
			return int64(n)
		case int64:
			return n
		}
		return 0
	}
	read := func(id string, offset int64, waitMS int) (string, int64, map[string]any) {
		t.Helper()
		response := ok("terminal_read", map[string]any{"session_id": id, "offset": offset, "wait_ms": waitMS})
		text := firstString(response, "data")
		if firstString(response, "encoding") == "base64" {
			raw, err := base64.StdEncoding.DecodeString(text)
			if err != nil {
				t.Fatalf("terminal_read returned broken base64: %v", err)
			}
			text = string(raw)
		}
		return text, number(response["next_offset"]), response
	}
	until := func(id string, offset *int64, needle string, timeout time.Duration) {
		t.Helper()
		deadline := time.Now().Add(timeout)
		var seen strings.Builder
		for time.Now().Before(deadline) {
			text, next, _ := read(id, *offset, 500)
			seen.WriteString(text)
			*offset = next
			if strings.Contains(seen.String(), needle) {
				return
			}
		}
		executorLog, _ := os.ReadFile(log.Name())
		t.Fatalf("terminal %s never showed %q; output so far: %q\n%s", id, needle, seen.String(), executorLog)
	}
	open := func(argv ...string) string {
		t.Helper()
		response := ok("terminal_open", map[string]any{"argv": argv, "cols": 80, "rows": 24})
		id := firstString(response, "session_id")
		if id == "" {
			t.Fatalf("terminal_open returned no session_id: %v", response)
		}
		return id
	}
	write := func(id, data string) {
		t.Helper()
		ok("terminal_write", map[string]any{"session_id": id, "data": data})
	}
	closed := func(id string, offset *int64, timeout time.Duration) map[string]any {
		t.Helper()
		deadline := time.Now().Add(timeout)
		for {
			_, next, response := read(id, *offset, 500)
			*offset = next
			if truthy(response["closed"]) {
				return response
			}
			if time.Now().After(deadline) {
				t.Fatalf("terminal %s is still open after %s", id, timeout)
			}
		}
	}

	// A shell sees the size it was opened with, and the size it was given.
	id := open("sh")
	var offset int64
	write(id, "stty size\r")
	until(id, &offset, "24 80", 20*time.Second)
	ok("terminal_resize", map[string]any{"session_id": id, "cols": 120, "rows": 40})
	write(id, "stty size\r")
	until(id, &offset, "40 120", 20*time.Second)
	write(id, "echo hunter2\r")
	until(id, &offset, "hunter2", 20*time.Second)
	if listed := ok("terminal_list", map[string]any{}); !strings.Contains(string(terminalJSON(t, listed)), id) {
		t.Fatalf("terminal_list does not show the open session: %v", listed)
	}

	// vim opens in the terminal and saves the file.
	path := filepath.Join(dir, "saved.txt")
	vim := open("vim", "-u", "NONE", "-N", path)
	var vimOffset int64
	if _, next, _ := read(vim, vimOffset, 10000); next == 0 {
		t.Fatal("vim printed nothing")
	} else {
		vimOffset = next
	}
	time.Sleep(time.Second)
	write(vim, "ihello\x1b:wq\r")
	closed(vim, &vimOffset, 20*time.Second)
	saved, err := os.ReadFile(path)
	if err != nil || string(saved) != "hello\n" {
		t.Fatalf("vim saved %q (%v), want %q", saved, err, "hello\n")
	}

	// top keeps refreshing.
	top := firstString(ok("terminal_open", map[string]any{"argv": []string{"top", "-d", "1"}, "cols": 200, "rows": 50}), "session_id")
	if top == "" {
		t.Fatal("terminal_open returned no session_id for top")
	}
	var topOffset int64
	var frames strings.Builder
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline) && strings.Count(frames.String(), "load average") < 2; {
		text, next, _ := read(top, topOffset, 1000)
		topOffset = next
		frames.WriteString(text)
	}
	if strings.Count(frames.String(), "load average") < 2 {
		t.Fatalf("top showed %d frames in 20 seconds", strings.Count(frames.String(), "load average"))
	}
	ok("terminal_close", map[string]any{"session_id": top})
	ok("terminal_close", map[string]any{"session_id": id})

	// A terminal nobody uses is closed by the setting.
	s.mu.Lock()
	s.settings.Values["terminal_idle_seconds"] = 5
	s.mu.Unlock()
	idle := open("sh")
	time.Sleep(12 * time.Second)
	_, _, idleResponse := read(idle, 0, 0)
	if !truthy(idleResponse["closed"]) || firstString(idleResponse, "close_reason") != "idle" {
		t.Fatalf("an idle terminal was not closed by the setting: %v", idleResponse)
	}
	s.mu.Lock()
	s.settings.Values["terminal_idle_seconds"] = 900
	s.mu.Unlock()
	time.Sleep(3 * time.Second) // the machine reads the setting from its next poll

	// A dropped client connection and a 30 second break of the executor's link
	// do not lose the session.
	resumed := open("sh")
	var resumedOffset int64
	write(resumed, "echo before\r")
	until(resumed, &resumedOffset, "before", 20*time.Second)
	dropped, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(300 * time.Millisecond); cancel() }()
	if status, body := call(dropped, token, "terminal_read", map[string]any{"session_id": resumed, "offset": resumedOffset, "wait_ms": 10000}); status != 0 {
		t.Fatalf("a dropped client connection was answered: %d %v", status, body)
	}
	cut.Store(true)
	time.Sleep(30 * time.Second)
	cut.Store(false)
	write(resumed, "echo alive\r")
	until(resumed, &resumedOffset, "alive", 30*time.Second)
	ok("terminal_close", map[string]any{"session_id": resumed})

	// The output buffer is bounded: a flood keeps only its last part.
	flood := open("sh", "-c", "head -c 400000 /dev/zero | tr '\\0' x")
	var floodOffset int64
	closed(flood, &floodOffset, 30*time.Second)
	floodResponse := ok("terminal_read", map[string]any{"session_id": flood, "offset": 0, "wait_ms": 0, "max_bytes": 262144})
	if next, skipped := number(floodResponse["next_offset"]), number(floodResponse["skipped_bytes"]); skipped <= 0 || next < 400000 || next-skipped > 262144 {
		t.Fatalf("flood: next=%d skipped=%d, want skipped>0, next>=400000 and at most 262144 bytes kept", next, skipped)
	}

	// Without the right to run commands there is no terminal.
	if status, body := call(context.Background(), reader, "terminal_open", map[string]any{"argv": []string{"sh"}}); status != http.StatusForbidden {
		t.Fatalf("a profile without shell_exec got %d %v, want 403", status, body)
	}

	// The terminal window of CloudOS reaches the same calls through its own
	// endpoint.
	cloudRaw, _ := json.Marshal(map[string]any{"target": "shell:test", "action": "list"})
	cloudRequest, err := http.NewRequest(http.MethodPost, web.URL+"/api/v1/cloud-os/shell/terminal", bytes.NewReader(cloudRaw))
	if err != nil {
		t.Fatal(err)
	}
	cloudRequest.Header.Set("Authorization", "Bearer "+token)
	cloudRequest.Header.Set("Content-Type", "application/json")
	cloudAnswer, err := (&http.Client{Timeout: 60 * time.Second}).Do(cloudRequest)
	if err != nil {
		t.Fatal(err)
	}
	defer cloudAnswer.Body.Close()
	cloudBody, _ := io.ReadAll(cloudAnswer.Body)
	if cloudAnswer.StatusCode != 200 || !strings.Contains(string(cloudBody), `"status":"completed"`) {
		t.Fatalf("the CloudOS terminal endpoint answered %d %s", cloudAnswer.StatusCode, cloudBody)
	}

	// The Hub keeps no task record of terminal traffic.
	s.mu.Lock()
	jobsAfter := len(s.shellJobs)
	s.mu.Unlock()
	if jobsAfter != jobsBefore {
		t.Fatalf("terminal calls left %d task records in the Hub", jobsAfter-jobsBefore)
	}

	// The call journal records the start and the end of every session and no
	// keystroke.
	time.Sleep(3 * time.Second)
	journal := terminalJournalText(t, journalDir)
	for _, session := range []string{id, vim, top, idle, resumed, flood} {
		if !strings.Contains(journal, `"id":"`+session+`"`) {
			t.Fatalf("the journal has no start record for %s", session)
		}
		if !strings.Contains(journal, `{"end":"`+session+`"`) {
			t.Fatalf("the journal has no end record for %s", session)
		}
	}
	if strings.Contains(journal, "hunter2") {
		t.Fatal("the journal stored what was typed into the terminal")
	}
}

func terminalJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func terminalJournalText(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("call journal directory: %v", err)
	}
	var text strings.Builder
	for _, entry := range entries {
		file, err := os.Open(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		reader, err := gzip.NewReader(file)
		if err != nil {
			file.Close()
			t.Fatalf("call journal segment %s: %v", entry.Name(), err)
		}
		raw, err := io.ReadAll(reader)
		reader.Close()
		file.Close()
		// The executor is still running: its last gzip member may be open.
		if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("call journal segment %s: %v", entry.Name(), err)
		}
		text.Write(raw)
	}
	return text.String()
}
