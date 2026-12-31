package hub

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Owner decision 31.12 ("Да, как терминал"): a full-access caller without a
// filesystem policy of its own transfers files with the shell's coverage.
// Readonly callers, bound profiles and other tools stay as they are.
func TestTransferShellParityDecision(t *testing.T) {
	roots := []string{"/srv/files"}
	bound := &filesystemACLPolicy{ProfileID: "scoped", ReadRoots: &roots}
	for _, tc := range []struct {
		tool, mode string
		policy     *filesystemACLPolicy
		want       bool
	}{
		{"file_transfer", accessModeFull, nil, true},
		{"file_transfer", accessModeReadonly, nil, false},
		{"file_transfer", accessModeFull, bound, false},
		{"shell_exec", accessModeFull, nil, false},
		{"file_editor", accessModeFull, nil, false},
		{"system_inspect", accessModeFull, nil, false},
	} {
		if got := transferShellParity(tc.tool, tc.policy, tc.mode); got != tc.want {
			t.Errorf("%s policy=%v mode=%s: parity=%v want %v", tc.tool, tc.policy != nil, tc.mode, got, tc.want)
		}
	}
}

func TestTransferShellParityIsMarkedOnlyForUnboundFullCallers(t *testing.T) {
	s := New(Config{ConfigDir: t.TempDir()})
	defer s.Close()
	s.mu.Lock()
	s.agents["shell:parity"] = &Agent{AgentID: "shell:parity", Status: "online", Meta: map[string]any{"approved": true, "server_id": "parity-device", "fingerprint": "parity-pin", "file_transfer_version": 4, "filesystem_acl_version": 2}}
	s.mu.Unlock()
	full := requestWithAuthClaims(httptest.NewRequest(http.MethodPost, "/mcp", nil), map[string]any{"client_id": "owner", "jti": "owner-token", "sub": "owner", "scope": "gptadmin.exec"})
	reader := requestWithAuthClaims(httptest.NewRequest(http.MethodPost, "/mcp", nil), map[string]any{"client_id": "reader", "jti": "reader-token", "sub": "reader", "scope": "gptadmin.read"})
	roots := []string{"/srv/files"}
	scoped := requestWithAccessProfile(full, AccessProfile{ID: "scoped", Version: 1, AccessMode: accessModeFull, ApprovalMode: approvalModeUnrestricted, ReadRoots: &roots, WriteRoots: &roots})
	queued := func(r *http.Request) *shellJob {
		t.Helper()
		// The dispatcher's inputs: the request and the policy it resolved for it.
		args := map[string]any{"action": "stat", "path": "/tmp"}
		policy, err := s.toolFilesystemACL(r, "file:parity", "file_transfer", args)
		if err != nil {
			t.Fatal(err)
		}
		result := s.callShellToolWithFilesystemACLForRequest(r, "file:parity", "file_transfer", args, true, time.Second, "", "", nil, policy)
		s.mu.Lock()
		defer s.mu.Unlock()
		job := s.shellJobs[firstString(result, "job_id")]
		if job == nil {
			t.Fatalf("transfer was not queued: %+v", result)
		}
		return job
	}
	wire := func(job *shellJob) string {
		t.Helper()
		s.mu.Lock()
		defer s.mu.Unlock()
		encoded, err := s.encodeShellQueueJobLocked(job, httptest.NewRequest(http.MethodGet, "/queue/parity", nil))
		if err != nil {
			t.Fatal(err)
		}
		return string(encoded)
	}
	owner := queued(full)
	if !owner.TransferShellParity || owner.FilesystemACL != nil || !strings.Contains(wire(owner), `"transfer_shell_parity":true`) {
		t.Fatalf("full unbound caller lost parity: parity=%v acl=%v wire=%s", owner.TransferShellParity, owner.FilesystemACL, wire(owner))
	}
	if job := queued(reader); job.TransferShellParity || strings.Contains(wire(job), "transfer_shell_parity") {
		t.Fatal("readonly caller gained parity")
	}
	if job := queued(scoped); job.TransferShellParity || job.FilesystemACL == nil || strings.Contains(wire(job), "transfer_shell_parity") || !strings.Contains(wire(job), `"filesystem_acl"`) {
		t.Fatal("bound profile gained parity or lost its policy")
	}
}
