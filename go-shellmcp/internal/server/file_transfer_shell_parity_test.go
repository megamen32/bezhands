package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	nodehub "github.com/megamen32/gptadmin/go-shellmcp/internal/hub"
)

// Owner decision 31.12 ("Да, как терминал"): a full-access caller without a
// filesystem policy of its own transfers files with the terminal's coverage,
// under the OS permissions alone. The Hub marks the job (see transferScope).
func TestFileTransferShellParityReachesOutsideInspectRoots(t *testing.T) {
	s, _ := transferTestServer(t)
	outside, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := withTransferShellParity(context.Background())
	if stat := transferTestCall(t, s, ctx, map[string]any{"action": "stat", "path": outside}); stat["is_dir"] != true {
		t.Fatalf("parity stat: %v", stat)
	}
	data := []byte("parity-payload")
	path := filepath.Join(outside, "parity.bin")
	opened := transferTestCall(t, s, ctx, map[string]any{"action": "upload_begin", "path": path, "size": len(data), "sha256": transferDigest(data)})
	transferTestCall(t, s, ctx, map[string]any{"action": "upload_chunk", "path": path, "transfer_id": opened["transfer_id"], "offset": 0, "data_base64": base64.StdEncoding.EncodeToString(data)})
	transferTestCall(t, s, ctx, map[string]any{"action": "upload_commit", "path": path, "transfer_id": opened["transfer_id"]})
	if disk, e := os.ReadFile(path); e != nil || !bytes.Equal(disk, data) {
		t.Fatal("parity upload did not land", e)
	}
	snap := transferTestCall(t, s, ctx, map[string]any{"action": "download_begin", "path": path})
	if snap["sha256"] != transferDigest(data) {
		t.Fatal("parity download digest", snap)
	}
	transferTestCall(t, s, ctx, map[string]any{"action": "download_abort", "path": path, "transfer_id": snap["transfer_id"]})
	// The terminal's coverage keeps the channel's own rules: a clean absolute
	// path and no write or read through a symbolic link at the destination.
	if e := os.Symlink(filepath.Join(outside, "parity.bin"), filepath.Join(outside, "alias")); e != nil {
		t.Skip(e)
	}
	for _, target := range []string{outside + "/../x", "relative", filepath.Join(outside, "alias")} {
		if _, e := s.mcpFileTransfer(ctx, map[string]any{"action": "upload_begin", "path": target, "size": 0, "sha256": transferDigest(nil)}); e == nil {
			t.Error("parity accepted path", target)
		}
	}
	if _, e := s.mcpFileTransfer(ctx, map[string]any{"action": "download_begin", "path": filepath.Join(outside, "alias")}); e == nil {
		t.Error("parity downloaded through a symbolic link")
	}
}

// Negative tests that must keep failing: without the marker the fallback
// class stays inside the configured roots, a delivered policy is never widened
// by the marker, and a handle belongs to exactly one scope.
func TestFileTransferShellParityKeepsPlainScopeBoundProfilesAndHandles(t *testing.T) {
	s, allowed := transferTestServer(t)
	outside, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const outsideRoots = "outside configured filesystem ACL roots"
	const foreign = "unauthorized transfer"
	plain, parity := context.Background(), withTransferShellParity(context.Background())
	data := []byte("denied")
	upload := map[string]any{"action": "upload_begin", "path": filepath.Join(outside, "no.bin"), "size": len(data), "sha256": transferDigest(data)}
	if _, e := s.mcpFileTransfer(plain, upload); e == nil || !strings.Contains(e.Error(), outsideRoots) {
		t.Fatal("plain fallback left the configured roots", e)
	}
	if _, e := s.mcpFileTransfer(plain, map[string]any{"action": "stat", "path": outside}); e == nil || !strings.Contains(e.Error(), outsideRoots) {
		t.Fatal("plain fallback stat left the configured roots", e)
	}
	roots := []string{allowed}
	bound := &nodehub.FilesystemACL{Version: 1, ProfileID: "p", ProfileVersion: 1, RootsDigest: "v1", ReadRoots: &roots, WriteRoots: &roots}
	scoped := withFilesystemACL(parity, bound)
	if _, e := s.mcpFileTransfer(scoped, upload); e == nil || !strings.Contains(e.Error(), outsideRoots) {
		t.Fatal("parity widened a bound profile", e)
	}
	if _, e := s.mcpFileTransfer(scoped, map[string]any{"action": "stat", "path": outside}); e == nil || !strings.Contains(e.Error(), outsideRoots) {
		t.Fatal("parity widened a bound profile stat", e)
	}
	if e := os.Symlink(outside, filepath.Join(allowed, "escape")); e != nil {
		t.Skip(e)
	}
	if _, e := s.mcpFileTransfer(scoped, map[string]any{"action": "stat", "path": filepath.Join(allowed, "escape", "no.bin")}); e == nil {
		t.Fatal("bound profile followed a symbolic link out of its roots")
	}
	opened := transferTestCall(t, s, parity, upload)
	chunk := map[string]any{"action": "upload_chunk", "path": upload["path"], "transfer_id": opened["transfer_id"], "offset": 0, "data_base64": base64.StdEncoding.EncodeToString(data)}
	// Their roots refuse the path before the handle is looked up: either way a
	// handle is never resumed across scopes.
	for name, ctx := range map[string]context.Context{"plain": plain, "bound": scoped} {
		_, e := s.mcpFileTransfer(ctx, chunk)
		if e == nil || !(strings.Contains(e.Error(), foreign) || strings.Contains(e.Error(), outsideRoots)) {
			t.Fatalf("%s scope resumed a parity handle: %v", name, e)
		}
	}
	inside := map[string]any{"action": "upload_begin", "path": filepath.Join(allowed, "inside.bin"), "size": len(data), "sha256": transferDigest(data)}
	scopedOpened := transferTestCall(t, s, scoped, inside)
	scopedChunk := map[string]any{"action": "upload_chunk", "path": inside["path"], "transfer_id": scopedOpened["transfer_id"], "offset": 0, "data_base64": base64.StdEncoding.EncodeToString(data)}
	for name, ctx := range map[string]context.Context{"parity": parity, "plain": plain} {
		if _, e := s.mcpFileTransfer(ctx, scopedChunk); e == nil || !strings.Contains(e.Error(), foreign) {
			t.Fatalf("%s scope resumed a bound-profile handle: %v", name, e)
		}
	}
	transferTestCall(t, s, scoped, scopedChunk)
	transferTestCall(t, s, scoped, map[string]any{"action": "upload_commit", "path": inside["path"], "transfer_id": scopedOpened["transfer_id"]})
	transferTestCall(t, s, parity, chunk)
	transferTestCall(t, s, parity, map[string]any{"action": "upload_commit", "path": upload["path"], "transfer_id": opened["transfer_id"]})
}
