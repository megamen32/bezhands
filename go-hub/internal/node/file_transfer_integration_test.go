package node

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/megamen32/gptadmin/go-hub/internal/hub"
	shell "github.com/megamen32/gptadmin/go-shellmcp/runtime"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func findTransfer(value any) map[string]any {
	switch v := value.(type) {
	case map[string]any:
		if x, ok := v["transfer"].(map[string]any); ok {
			return x
		}
		for _, x := range v {
			if r := findTransfer(x); r != nil {
				return r
			}
		}
	case []any:
		for _, x := range v {
			if r := findTransfer(x); r != nil {
				return r
			}
		}
	case string:
		if strings.HasPrefix(v, "{") {
			var x any
			if json.Unmarshal([]byte(v), &x) == nil {
				return findTransfer(x)
			}
		}
	}
	return nil
}
func TestRealPrivateBinaryTransferThroughHub(t *testing.T) {
	// macOS temporary directories may be reached through /var symlink aliases.
	// The transfer contract intentionally accepts canonical roots only.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	router := hub.New(hub.Config{ConfigDir: filepath.Join(dir, "hub"), CtlToken: "binary-test-control-token", ShellToken: "binary-test-shell-token", DefaultTimeout: 20 * time.Second})
	defer router.Close()
	web := httptest.NewServer(router.Handler())
	defer web.Close()
	settings, _ := http.NewRequest(http.MethodPut, web.URL+"/admin/api/settings", strings.NewReader(`{"file_transfer_chunk_bytes":32768,"file_transfer_concurrency":2,"file_transfer_expiry_seconds":60}`))
	settings.Header.Set("Authorization", "Bearer binary-test-control-token")
	settingsResponse, err := http.DefaultClient.Do(settings)
	if err != nil {
		t.Fatal(err)
	}
	settingsResponse.Body.Close()
	if settingsResponse.StatusCode != http.StatusOK {
		t.Fatalf("transfer settings rejected: %d", settingsResponse.StatusCode)
	}
	cfg := shell.Config{Name: "binary-transfer-integration", Token: "binary-test-local-token-12345678901234567890", HubURL: web.URL, IdentityDir: filepath.Join(dir, "identity"), SpillDir: filepath.Join(dir, "spill"), OutboxDir: filepath.Join(dir, "outbox"), QueueEnabled: true, Mode: "long_poll", QueueTimeout: 1, HeartbeatEnabled: true, HeartbeatInterval: time.Second, PollInterval: time.Second, ExecTimeout: 20, LogLimit: 8192, DisableSelfUpdate: true, DefaultHome: dir, DefaultCwd: dir, InspectRoots: []string{dir}}
	executor := shell.New(cfg)
	defer executor.Close()
	name, identity, err := executor.LocalIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if err = router.RegisterLocalExecutor(name, identity, cfg.Token); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- executor.ListenAndServeContext(ctx) }()
	defer func() { cancel(); <-done }()
	// current is the test the helpers report to: this test, or the subtest that runs now.
	current := t
	run := func(container, token, tool string, args map[string]any) (map[string]any, string) {
		current.Helper()
		a, _ := json.Marshal(args)
		code := fmt.Sprintf("return await mcp.call(%q,%q,%s);", "file:"+name, tool, a)
		payload, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": container, "arguments": map[string]any{"code": code, "max_output_bytes": 65536, "timeout_ms": 30000}}})
		request, _ := http.NewRequest("POST", web.URL+"/mcp", bytes.NewReader(payload))
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Content-Type", "application/json")
		response, e := http.DefaultClient.Do(request)
		if e != nil {
			current.Fatal(e)
		}
		raw, _ := io.ReadAll(response.Body)
		response.Body.Close()
		if response.StatusCode != 200 {
			current.Fatalf("MCP status=%d body=%s", response.StatusCode, raw)
		}
		var value any
		if e = json.Unmarshal(raw, &value); e != nil {
			current.Fatalf("response=%s error=%v", raw, e)
		}
		return findTransfer(value), string(raw)
	}
	// A read-only client is shown the `ro` container instead of `exec`.
	invoke := func(token, tool string, args map[string]any) (map[string]any, string) {
		return run("exec", token, tool, args)
	}
	call := func(args map[string]any) (map[string]any, string) {
		return invoke("binary-test-control-token", "file_transfer", args)
	}
	must := func(args map[string]any) map[string]any {
		current.Helper()
		r, raw := call(args)
		if r == nil {
			current.Fatalf("transfer missing: %s", raw)
		}
		return r
	}
	data := bytes.Repeat([]byte{0, 255, 128, 1, 13, 10, 42}, 22000)
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	path := filepath.Join(dir, "real-binary.bin")
	begin := must(map[string]any{"action": "upload_begin", "path": path, "size": len(data), "sha256": digest})
	if begin["chunk_bytes"] != float64(32768) {
		t.Fatalf("executor did not use configured chunk: %v", begin)
	}
	expires, err := time.Parse(time.RFC3339, begin["expires_at"].(string))
	if err != nil || time.Until(expires) < 45*time.Second || time.Until(expires) > 61*time.Second {
		t.Fatalf("executor did not use configured expiry: %v", begin)
	}
	secondPath := filepath.Join(dir, "second.bin")
	second := must(map[string]any{"action": "upload_begin", "path": secondPath, "size": len(data), "sha256": digest})
	if r, raw := call(map[string]any{"action": "upload_begin", "path": filepath.Join(dir, "third.bin"), "size": len(data), "sha256": digest}); r != nil || !strings.Contains(raw, "capacity") {
		t.Fatalf("configured concurrency not enforced: %s", raw)
	}
	must(map[string]any{"action": "upload_abort", "path": secondPath, "transfer_id": second["transfer_id"]})
	id := begin["transfer_id"]
	for offset := 0; offset < len(data); {
		end := offset + 32768
		if end > len(data) {
			end = len(data)
		}
		args := map[string]any{"action": "upload_chunk", "path": path, "transfer_id": id, "offset": offset, "data_base64": base64.StdEncoding.EncodeToString(data[offset:end])}
		must(args)
		if offset == 0 {
			must(args)
		}
		offset = end
	}
	if _, e := os.Stat(path); !os.IsNotExist(e) {
		t.Fatal("target visible before commit")
	}
	must(map[string]any{"action": "upload_commit", "path": path, "transfer_id": id})
	disk, e := os.ReadFile(path)
	if e != nil || !bytes.Equal(disk, data) {
		t.Fatal("real target differs", e)
	}
	snap := must(map[string]any{"action": "download_begin", "path": path})
	if snap["sha256"] != digest {
		t.Fatal("download digest", snap)
	}
	var downloaded []byte
	for offset := 0; offset < len(data); {
		r := must(map[string]any{"action": "download_chunk", "path": path, "transfer_id": snap["transfer_id"], "offset": offset, "max_bytes": 32768})
		chunk, e := base64.StdEncoding.Strict().DecodeString(r["data_base64"].(string))
		if e != nil {
			t.Fatal(e)
		}
		downloaded = append(downloaded, chunk...)
		offset = int(r["next_offset"].(float64))
	}
	if !bytes.Equal(downloaded, data) {
		t.Fatal("real downloaded bytes differ")
	}
	must(map[string]any{"action": "download_abort", "path": path, "transfer_id": snap["transfer_id"]})
	outside, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Owner decision 31.12 ("Да, как терминал"): the full-access control caller
	// transfers files outside the executor's configured roots exactly like its
	// shell. The download digest must equal a direct OS read.
	t.Run("owner transfer parity outside executor roots", func(t *testing.T) {
		current = t
		for _, folder := range []string{"/tmp", outside} {
			if stat := must(map[string]any{"action": "stat", "path": folder}); stat["is_dir"] != true {
				t.Fatalf("parity stat %s: %v", folder, stat)
			}
		}
		hosts, e := os.ReadFile("/etc/hosts")
		if e != nil {
			t.Fatal(e)
		}
		hostsSum := sha256.Sum256(hosts)
		hostsSnap := must(map[string]any{"action": "download_begin", "path": "/etc/hosts"})
		if hostsSnap["sha256"] != hex.EncodeToString(hostsSum[:]) {
			t.Fatalf("/etc/hosts digest mismatch: %v", hostsSnap)
		}
		must(map[string]any{"action": "download_abort", "path": "/etc/hosts", "transfer_id": hostsSnap["transfer_id"]})
		payload := []byte("parity-payload")
		sum := sha256.Sum256(payload)
		uploaded := filepath.Join(outside, "parity.bin")
		opened := must(map[string]any{"action": "upload_begin", "path": uploaded, "size": len(payload), "sha256": hex.EncodeToString(sum[:])})
		must(map[string]any{"action": "upload_chunk", "path": uploaded, "transfer_id": opened["transfer_id"], "offset": 0, "data_base64": base64.StdEncoding.EncodeToString(payload)})
		must(map[string]any{"action": "upload_commit", "path": uploaded, "transfer_id": opened["transfer_id"]})
		if disk, e := os.ReadFile(uploaded); e != nil || !bytes.Equal(disk, payload) {
			t.Fatal("parity upload did not land", e)
		}
	})
	// Read-only and root-bound callers are outside the decision: both keep the
	// refusal of paths beyond their roots, inside the roots both still work.
	t.Run("readonly and root-bound callers keep the refusal", func(t *testing.T) {
		current = t
		admin := func(method, route string, body any) map[string]any {
			t.Helper()
			encoded, _ := json.Marshal(body)
			req, _ := http.NewRequest(method, web.URL+route, bytes.NewReader(encoded))
			req.Header.Set("Authorization", "Bearer binary-test-control-token")
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("If-Match", "*")
			resp, e := http.DefaultClient.Do(req)
			if e != nil {
				t.Fatal(e)
			}
			var out map[string]any
			e = json.NewDecoder(resp.Body).Decode(&out)
			resp.Body.Close()
			if e != nil || resp.StatusCode != http.StatusOK {
				t.Fatalf("%s %s: %d %v", method, route, resp.StatusCode, e)
			}
			return out
		}
		refused := func(container, token, action, target string) {
			t.Helper()
			if r, raw := run(container, token, "file_transfer", map[string]any{"action": action, "path": target}); r != nil || !strings.Contains(raw, "outside configured filesystem ACL roots") {
				t.Fatalf("%s left the configured roots: %s", action, raw)
			}
		}
		within := func(container, token string) {
			t.Helper()
			if r, raw := run(container, token, "file_transfer", map[string]any{"action": "stat", "path": path, "hash": true}); r == nil || r["sha256"] != digest {
				t.Fatalf("caller lost the path inside its own roots: %s", raw)
			}
		}
		reader := admin(http.MethodPost, "/admin/api/mcp/issue-token", map[string]any{"client_id": "transfer-reader", "role": "client", "access_mode": "readonly", "ttl_days": 1})["access_token"].(string)
		within("ro", reader)
		refused("ro", reader, "stat", outside)
		refused("ro", reader, "download_begin", "/etc/hosts")
		bound := admin(http.MethodPost, "/admin/api/mcp/issue-token", map[string]any{"client_id": "transfer-bound", "role": "client", "access_mode": "full", "ttl_days": 1})
		admin(http.MethodPut, "/admin/api/access-profiles/transfer-bound", map[string]any{"access_mode": "full", "approval_mode": "unrestricted", "allowed_targets": []string{"*"}, "allowed_tools": []string{"*"}, "read_roots": []string{dir}, "write_roots": []string{dir}})
		admin(http.MethodPut, "/admin/api/client-bindings/"+bound["token_id"].(string), map[string]any{"profile_id": "transfer-bound", "profile_version": 1, "binding_revision": 0, "confirm": true})
		scoped := bound["access_token"].(string)
		within("exec", scoped)
		refused("exec", scoped, "stat", outside)
		refused("exec", scoped, "download_begin", "/etc/hosts")
		refused("exec", scoped, "upload_begin", filepath.Join(outside, "scoped.bin"))
	})
	t.Run("owner inspection outside executor default folders", func(t *testing.T) {
		current = t
		outside, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(outside, "summary.txt")
		if err := os.WriteFile(file, []byte("verified-owner-summary"), 0600); err != nil {
			t.Fatal(err)
		}
		for _, role := range []string{"client", "owner"} {
			body, _ := json.Marshal(map[string]any{"client_id": "inspect-" + role, "role": role, "access_mode": "full", "ttl_days": 1})
			req, _ := http.NewRequest("POST", web.URL+"/admin/api/mcp/issue-token", bytes.NewReader(body))
			req.Header.Set("Authorization", "Bearer binary-test-control-token")
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			var issued struct {
				Token string `json:"access_token"`
			}
			err = json.NewDecoder(resp.Body).Decode(&issued)
			resp.Body.Close()
			if err != nil || issued.Token == "" {
				t.Fatalf("issue %s: %d %v", role, resp.StatusCode, err)
			}
			_, raw := invoke(issued.Token, "system_inspect", map[string]any{"action": "read_file", "path": file})
			if strings.Contains(raw, "verified-owner-summary") != (role == "owner") || (role == "client" && !strings.Contains(raw, "outside configured filesystem ACL roots")) {
				t.Fatalf("%s: %s", role, raw)
			}
		}
	})
	t.Logf("Real authenticated MCP exec -> Hub queue -> Node -> filesystem -> download: bytes=%d sha256=%s", len(data), digest)
}
