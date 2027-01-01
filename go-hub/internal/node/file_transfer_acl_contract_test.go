//go:build unix

package node

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileTransferExplicitRootContract(t *testing.T) {
	web, executor, _ := transferUXHarness(t)
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	approved := filepath.Join(parent, "approved")
	outside := filepath.Join(parent, "approved-sibling")
	for _, dir := range []string{approved, outside} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	const marker = "file-transfer-acl-probe"
	probe := filepath.Join(approved, "probe.txt")
	if err := os.WriteFile(probe, []byte(marker), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(approved, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}

	request := func(method, path, token, key string, payload map[string]any) []byte {
		t.Helper()
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(method, web.URL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		if method == http.MethodPut {
			req.Header.Set("If-Match", "*")
		}
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s %s: HTTP %d: %s", method, path, resp.StatusCode, raw)
		}
		return raw
	}
	issue := func(id, profile, role string) string {
		t.Helper()
		raw := request(http.MethodPost, "/admin/api/mcp/issue-token", "binary-test-control-token", "issue-"+id, map[string]any{
			"client_id": id, "role": role, "profile_id": profile, "access_mode": "full", "ttl_days": 1,
		})
		var record struct {
			Token string `json:"access_token"`
		}
		if err := json.Unmarshal(raw, &record); err != nil || record.Token == "" {
			t.Fatalf("issue %s: missing token (%v)", id, err)
		}
		return record.Token
	}
	invoke := func(token, target, tool string, args map[string]any) (map[string]any, string) {
		t.Helper()
		params, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		code := fmt.Sprintf("return await mcp.call(%q,%q,%s);", target, tool, params)
		raw := request(http.MethodPost, "/mcp", token, "", map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": "exec", "arguments": map[string]any{"code": code, "timeout_ms": 30000}},
		})
		var value any
		if err := json.Unmarshal(raw, &value); err != nil {
			t.Fatalf("MCP response: %s (%v)", raw, err)
		}
		return findTransfer(value), string(raw)
	}
	target := "file:" + executor
	call := func(token string, args map[string]any) (map[string]any, string) {
		t.Helper()
		return invoke(token, target, "file_transfer", args)
	}
	must := func(token string, args map[string]any) map[string]any {
		t.Helper()
		result, raw := call(token, args)
		if result == nil {
			t.Fatalf("%s did not succeed: %s", args["action"], raw)
		}
		return result
	}
	deny := func(token string, args map[string]any, reason string) {
		t.Helper()
		result, raw := call(token, args)
		if result != nil || !strings.Contains(raw, reason) {
			t.Fatalf("%s: expected %q, got %s", args["action"], reason, raw)
		}
	}

	unbound := issue("unbound-owner", "", "owner")
	_, raw := invoke(unbound, "shell:"+executor, "shell_exec", map[string]any{"argv": []string{"cat", probe}})
	if !strings.Contains(raw, marker) {
		t.Fatalf("authorized shell did not read the probe: %s", raw)
	}
	path := filepath.Join(approved, "upload.bin")
	begin := map[string]any{"action": "upload_begin", "path": path, "size": 0, "sha256": fmt.Sprintf("%x", sha256.Sum256(nil))}
	stat := map[string]any{"action": "stat", "path": approved}
	const outsideRoots = "path is outside configured filesystem ACL roots"
	deny(unbound, stat, outsideRoots)
	deny(unbound, begin, outsideRoots)

	// The root is deliberately not in the executor defaults. The real Hub
	// must deliver and revalidate the explicit profile policy at execution.
	for _, profile := range []string{"scoped-owner", "same-roots-peer"} {
		request(http.MethodPut, "/admin/api/access-profiles/"+profile, "binary-test-control-token", "create-"+profile, map[string]any{
			"id": profile, "access_mode": "full", "allowed_targets": []string{"hub", target},
			"allowed_tools": []string{"exec", "file_transfer"}, "read_roots": []string{approved}, "write_roots": []string{approved},
		})
	}
	owner := issue("owner-with-root", "scoped-owner", "owner")
	if entry := must(owner, stat); entry["path"] != approved || entry["is_dir"] != true {
		t.Fatalf("stat did not verify the approved directory: %v", entry)
	}
	upload := must(owner, begin)
	handle, ok := upload["transfer_id"].(string)
	if !ok || handle == "" {
		t.Fatalf("upload_begin returned no handle: %v", upload)
	}
	commit := map[string]any{"action": "upload_commit", "path": path, "transfer_id": handle}
	peer := issue("peer-with-same-root", "same-roots-peer", "client")
	must(peer, stat)
	deny(peer, commit, "unknown, expired or unauthorized transfer")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("rejected commit changed the destination: %v", err)
	}
	must(owner, commit)
	if data, err := os.ReadFile(path); err != nil || len(data) != 0 {
		t.Fatalf("owner commit failed to create the requested empty file: bytes=%d error=%v", len(data), err)
	}

	deny(owner, map[string]any{"action": "stat", "path": outside}, outsideRoots)
	for _, tc := range []struct{ path, reason string }{
		{filepath.Join(outside, "denied.bin"), outsideRoots},
		{approved + string(os.PathSeparator) + ".." + string(os.PathSeparator) + "denied.bin", "clean absolute path"},
		{filepath.Join(link, "denied.bin"), "symlink"},
	} {
		denied := map[string]any{"action": "upload_begin", "path": tc.path, "size": 0, "sha256": begin["sha256"]}
		deny(owner, denied, tc.reason)
	}
}
