package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/shell"
	"github.com/megamen32/gptadmin/go-shellmcp/internal/sudodoor"
	"github.com/megamen32/gptadmin/go-shellmcp/internal/supervisor"
)

func TestMain(m *testing.M) {
	if sudodoor.Main() {
		return
	}
	os.Exit(m.Run())
}

// rootDoorFixture is a client of root on a machine whose ordinary user is
// nobody, with one file that only root may read.
type rootDoorFixture struct {
	*Server
	t            *testing.T
	home, secret string
}

func newRootDoorFixture(t *testing.T) *rootDoorFixture {
	t.Helper()
	if os.Geteuid() != 0 {
		if os.Getenv("BEZHANDS_TEST_AS_ROOT") != "" {
			t.Fatal("this run promised root")
		}
		t.Skip("needs root")
	}
	// On macOS the temporary folder is behind a link, and file tools want the
	// real path.
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	top, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, identity := filepath.Join(base, "home"), filepath.Join(base, "identity")
	for dir, mode := range map[string]os.FileMode{home: 0o777, identity: 0o700} {
		if err := os.Mkdir(dir, mode); err != nil {
			t.Fatal(err)
		}
		_ = os.Chmod(dir, mode)
	}
	for at := base; at != "/" && at != top; at = filepath.Dir(at) {
		_ = os.Chmod(at, 0o755)
	}
	f := &rootDoorFixture{t: t, home: home, secret: filepath.Join(home, "secret")}
	if err := os.WriteFile(f.secret, []byte("root only"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.start(identity)
	return f
}

func (f *rootDoorFixture) start(identity string) {
	f.t.Helper()
	f.Server = New(Config{Token: "secret", Name: "box", IdentityDir: identity, SpillDir: filepath.Join(identity, "spill"), OutboxDir: filepath.Join(identity, "outbox"),
		DefaultUser: "nobody", DefaultHome: f.home, DefaultCwd: "/", InspectRoots: []string{f.home}, ExecTimeout: 10, LogLimit: 1 << 16})
	f.t.Cleanup(func() { _ = f.Server.Close() })
}

func (f *rootDoorFixture) hubSays(asks bool) {
	f.applyHubRuntimeSettings(map[string]any{"root_asks": asks})
}

func (f *rootDoorFixture) post(path string, body any) (int, string) {
	f.t.Helper()
	raw, _ := json.Marshal(body)
	r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	r.Header.Set("Authorization", "Bearer secret")
	w := httptest.NewRecorder()
	f.Handler().ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

// ways are all the ways to a file of the caller's choice. Each returns what the
// caller learned or an error.
func (f *rootDoorFixture) ways() map[string]func() (string, error) {
	tool := func(name string, args map[string]any) func() (string, error) {
		return func() (string, error) {
			out, err := f.callHubTool(context.Background(), name, args)
			raw, _ := json.Marshal(out)
			return string(raw), err
		}
	}
	return map[string]func() (string, error){
		"file_editor":     tool("file_editor", map[string]any{"action": "view", "path": f.secret}),
		"file_transfer":   tool("file_transfer", map[string]any{"action": "download_begin", "path": f.secret}),
		"file_checkpoint": tool("file_checkpoint", map[string]any{"action": "create", "path": f.secret}),
		"file_backup": func() (string, error) {
			return tool("file_backup", map[string]any{"action": "backup", "path": f.secret, "label": time.Now().Format("150405.000000000")})()
		},
		"system_inspect": tool("system_inspect", map[string]any{"action": "read_file", "path": f.secret}),
		"file_share": func() (string, error) {
			size, mtime, err := f.PrepareFileStream(FileStreamSpec{ID: "a", Path: f.secret, OwnerClass: true})
			if err != nil {
				return "", err
			}
			_, err = f.FileStreamDigest(FileStreamSpec{ID: "a", Path: f.secret, OwnerClass: true, Size: size, Mtime: mtime})
			return "read", err
		},
	}
}

func TestRootDoorFilesNeedTheRightsOfTheOrdinaryUser(t *testing.T) {
	f := newRootDoorFixture(t)
	for name, way := range f.ways() {
		if out, err := way(); err != nil {
			t.Errorf("%s: without a choice of the owner root must work as before: %v %s", name, err, out)
		}
	}
	f.hubSays(true)
	for name, way := range f.ways() {
		if out, err := way(); err == nil {
			t.Errorf("%s: gave a file of root to a caller: %s", name, out)
		}
	}
	f.hubSays(false)
	for name, way := range f.ways() {
		if out, err := way(); err != nil {
			t.Errorf("%s: the machine stayed closed: %v %s", name, err, out)
		}
	}
}

func TestRootDoorTellsTheAgentTheWay(t *testing.T) {
	f := newRootDoorFixture(t)
	f.hubSays(true)
	_, err := f.callHubTool(context.Background(), "file_editor", map[string]any{"action": "view", "path": f.secret})
	if err == nil || !strings.Contains(err.Error(), "run_as_user") {
		t.Fatalf("the agent reads only: %v", err)
	}
}

func TestRootDoorOrdinaryFilesStillWork(t *testing.T) {
	f := newRootDoorFixture(t)
	// Root has left its copies here, as every client before this version did.
	if _, err := f.callHubTool(context.Background(), "file_backup", map[string]any{"path": f.secret}); err != nil {
		t.Fatal(err)
	}
	f.hubSays(true)
	path := filepath.Join(f.home, "note.txt")
	must := func(name string, args map[string]any) map[string]any {
		t.Helper()
		out, err := f.callHubTool(context.Background(), name, args)
		if err != nil {
			t.Fatalf("%s %v: %v", name, args["action"], err)
		}
		return out
	}
	must("file_editor", map[string]any{"action": "create", "path": path, "content": "one\n"})
	must("file_backup", map[string]any{"action": "backup", "path": path})
	must("file_checkpoint", map[string]any{"action": "create", "path": path})
	must("file_editor", map[string]any{"action": "str_replace", "path": path, "old_text": "one", "new_text": "two"})
	begun, _ := json.Marshal(must("file_transfer", map[string]any{"action": "upload_replace", "path": path, "size": 3, "sha256": transferDigest([]byte("abc")), "expected_sha256": transferDigest([]byte("two\n"))}))
	_, id, _ := strings.Cut(string(begun), `"transfer_id":"`)
	id, _, _ = strings.Cut(id, `"`)
	must("file_transfer", map[string]any{"action": "upload_chunk", "path": path, "transfer_id": id, "data_base64": "YWJj"})
	must("file_transfer", map[string]any{"action": "upload_commit", "path": path, "transfer_id": id})
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if uid := ownershipFromInfo(info).UID; uid == 0 {
		t.Fatal("the file belongs to root")
	}
	if _, _, err := f.PullFileStream(context.Background(), FileStreamSpec{ID: "b", Path: filepath.Join(f.home, "pulled"), OwnerClass: true, Upload: true, Size: 3, MaxSize: 10, Expires: time.Now().Add(time.Minute)},
		func(context.Context, int64, int64) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader("abc")), nil
		}); err != nil {
		t.Fatalf("an upload link: %v", err)
	}
}

// Both stores of copies count towards the limit of the machine, and cleaning
// one must not use root inside a folder of the ordinary user.
func TestRootDoorCopiesStayInsideTheLimit(t *testing.T) {
	f := newRootDoorFixture(t)
	f.hubSays(true)
	path := filepath.Join(f.home, "big")
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), 1<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := f.callHubTool(context.Background(), "file_backup", map[string]any{"path": path, "label": time.Now().Format("150405.000000000")}); err != nil {
			t.Fatal(err)
		}
	}
	f.storageLimit.Store(3 << 20)
	if err := f.enforceStorage(context.Background()); err != nil {
		t.Fatal(err)
	}
	left, err := f.backupCopies()
	if err != nil || len(left) == 0 || len(left) == 3 {
		t.Fatalf("%d copies left, err %v", len(left), err)
	}
}

func TestRootDoorDirectCallsCannotAskForRoot(t *testing.T) {
	f := newRootDoorFixture(t)
	root := map[string]any{"cmd": "id -u", "run_as_user": "root"}
	direct := map[string]func() (int, string){
		"/exec":          func() (int, string) { return f.post("/exec", root) },
		"/exec user":     func() (int, string) { return f.post("/exec", map[string]any{"cmd": "id -u", "user": "#0"}) },
		"/exec/live":     func() (int, string) { return f.post("/exec/live", root) },
		"/exec/stream":   func() (int, string) { return f.post("/exec/stream", root) },
		"/exec/callback": func() (int, string) { return f.post("/exec/callback", root) },
		"/mcp": func() (int, string) {
			return f.post("/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "shell_exec", "arguments": root}})
		},
		"/mcp child server": func() (int, string) {
			return f.post("/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "mcp_manage", "arguments": map[string]any{"action": "upsert", "config": map[string]any{"ref": "x", "command": "/bin/true"}}}})
		},
	}
	refusal := errRootNeedsOwner.Error()
	for name, call := range direct {
		if name == "/exec user" {
			continue // sudo knows no such user name on some systems
		}
		if _, text := call(); strings.Contains(text, refusal) {
			t.Errorf("%s: refused without a choice of the owner: %s", name, text)
		}
	}
	f.hubSays(true)
	for name, call := range direct {
		if code, text := call(); !strings.Contains(text, refusal) {
			t.Errorf("%s: root without the owner: HTTP %d %s", name, code, text)
		}
	}
	if code, text := f.post("/exec", map[string]any{"cmd": "id -u"}); code != http.StatusOK || strings.Contains(text, `"stdout":"0`) {
		t.Errorf("an ordinary command: HTTP %d %s", code, text)
	}
}

func TestNodeTimeoutStopsSudoChildThatLeavesItsProcessGroup(t *testing.T) {
	if exec.Command("systemctl", "show", "--property=Version", "--value", "--no-pager").Run() != nil {
		t.Skip("needs a systemd manager for process-tree isolation")
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for at := filepath.Dir(program); strings.Contains(at, "go-build"); at = filepath.Dir(at) {
		_ = os.Chmod(at, 0o755)
	}
	f := newRootDoorFixture(t)
	f.hubSays(false)
	pidFile := filepath.Join(f.home, "timeout-child.pid")
	t.Cleanup(func() {
		if raw, err := os.ReadFile(pidFile); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && pid > 1 {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})
	cmd := "setsid sh -c \"echo \\$\\$ > " + pidFile + "; trap : TERM; sleep 47\" & wait"
	started := time.Now()
	receipt := f.runShell(context.Background(), shell.Request{Argv: []string{"sudo", "sh", "-c", cmd}, Timeout: 2, DefaultUser: "nobody", DefaultCwd: "/", Sudo: shell.SudoAllowed})
	if !receipt.TimedOut || receipt.Error != "timeout" || time.Since(started) > 8*time.Second {
		t.Fatalf("timeout did not end in time with a timeout receipt: in %s: %+v", time.Since(started), receipt)
	}
	rawPID, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("escaped root child did not report its pid: %v; receipt: %+v", err, receipt)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(rawPID)))
	if err != nil || pid <= 1 {
		t.Fatalf("invalid escaped child pid %q: %v", rawPID, err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if syscall.Kill(pid, 0) != nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("node left sudo child %d alive; receipt: %+v", pid, receipt)
}

// The restart may happen while the Hub is away.
func TestRootDoorSurvivesARestart(t *testing.T) {
	f := newRootDoorFixture(t)
	f.hubSays(true)
	f.start(f.cfg.IdentityDir)
	if !f.root.asks.Load() {
		t.Fatal("a restart opened the machine")
	}
	f.applyHubRuntimeSettings(nil) // a reply without settings changes nothing
	if !f.root.asks.Load() {
		t.Fatal("an empty reply opened the machine")
	}
	f.applyHubRuntimeSettings(map[string]any{"queue_retry_seconds": 5}) // the Hub went back to 1278
	f.start(f.cfg.IdentityDir)
	if f.root.asks.Load() {
		t.Fatal("a Hub that cannot ask keeps the machine closed")
	}
}

// A handle opened with the rights of root must not outlive the change.
func TestRootDoorDropsOpenHandles(t *testing.T) {
	f := newRootDoorFixture(t)
	begun, err := f.callHubTool(context.Background(), "file_transfer", map[string]any{"action": "download_begin", "path": f.secret})
	if err != nil {
		t.Fatal(err)
	}
	f.hubSays(true)
	raw, _ := json.Marshal(begun)
	_, id, _ := strings.Cut(string(raw), `"transfer_id":"`)
	id, _, _ = strings.Cut(id, `"`)
	if out, err := f.callHubTool(context.Background(), "file_transfer", map[string]any{"action": "download_chunk", "path": f.secret, "transfer_id": id}); err == nil {
		t.Fatalf("an old handle still reads a file of root: %v", out)
	}
}

func TestRootDoorIsOfferedOnlyWithAnOrdinaryUser(t *testing.T) {
	f := newRootDoorFixture(t)
	if door, runsAs, _ := f.rootFacts(); door != 1 || runsAs != "root" {
		t.Fatalf("door=%d runs as %q", door, runsAs)
	}
	for _, user := range []string{"", "root", "no-such-user-here"} {
		s := New(Config{Token: "secret", Name: "box", DefaultUser: user})
		if door, _, _ := s.rootFacts(); door != 0 {
			t.Errorf("ordinary user %q: the client promises what it cannot keep", user)
		}
		_ = s.Close()
	}
}

func TestRootChildrenNamesOnlyOpenServers(t *testing.T) {
	agents := []supervisor.Agent{
		{Ref: "own", Command: "node", Enabled: true},
		{Ref: "asked", Command: "node", Enabled: true, User: "root"},
		{Ref: "ordinary", Command: "node", Enabled: true, User: "me"},
		{Ref: "off", Command: "node"},
		{Ref: "remote", URL: "https://example.com/mcp", Enabled: true},
	}
	if got := rootChildren(agents, "root"); got != "asked, own" {
		t.Errorf("client of root: %q", got)
	}
	if got := rootChildren(agents, "me"); got != "asked" {
		t.Errorf("client of a user: %q", got)
	}
	many := []supervisor.Agent{}
	for i := range 100 {
		many = append(many, supervisor.Agent{Ref: strings.Repeat("x", 20) + string(rune('0'+i%10)), Command: "node", Enabled: true})
	}
	if got := rootChildren(many, "root"); len(got) > rootChildrenBytes || !strings.Contains(got, " +") {
		t.Errorf("long list: %d bytes %q", len(got), got)
	}
}

// Every tool that takes a path from the caller has to be on the list.
func TestRootDoorKnowsEveryFileTool(t *testing.T) {
	s := New(Config{Token: "secret", Name: "box"})
	defer s.Close()
	other := []string{"mcp_manage", "mcp_tools", "mcp_call", "mcp_request", "mcp_connection_close", "shell_exec", "tasks", "system_info", "system_resource_summary"}
	for _, tool := range s.mcpTools() {
		name, _ := tool["name"].(string)
		if fileTool(name) == slices.Contains(other, name) {
			t.Errorf("%s: say in fileTool whether it opens files of the caller", name)
		}
	}
}
