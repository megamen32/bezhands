package hub

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPendingInputEncryptedAndQuarantinedAfterRestart(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "hub")
	s := New(Config{ConfigDir: configDir})
	s.mu.Lock()
	owner, err := s.ensureTaskOwnerLocked()
	if err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	pending := &shellJob{ID: "pending-1", OwnerID: owner, Server: "haos", ToolName: "shell_exec", Status: "queued", CreatedAt: nowFloat(), Arguments: map[string]any{"cmd": "private-command-sentinel"}, Env: map[string]any{"PASSWORD": "private-env-sentinel"}, SecretValues: []string{"private-redaction-sentinel"}}
	s.shellJobs[pending.ID] = pending
	err = s.saveTaskStateLocked(pending.ID)
	s.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	records, err := s.readTaskRecords(pending.ID)
	if err != nil {
		t.Fatal(err)
	}
	saved := records.Shell[pending.ID]
	encoded, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"private-command-sentinel", "private-env-sentinel", "private-redaction-sentinel"} {
		if bytes.Contains(encoded, []byte(secret)) {
			t.Fatalf("plaintext leaked into persisted record: %s", secret)
		}
	}
	for _, path := range []string{s.taskDatabasePath(), s.taskDatabasePath() + "-wal", s.taskDatabasePath() + "-journal"} {
		data, readErr := os.ReadFile(path)
		if readErr != nil && !os.IsNotExist(readErr) {
			t.Fatal(readErr)
		}
		for _, secret := range []string{"private-command-sentinel", "private-env-sentinel", "private-redaction-sentinel"} {
			if bytes.Contains(data, []byte(secret)) {
				t.Fatal("plaintext leaked into SQLite or its journal")
			}
		}
	}
	if len(saved.SealedPending) == 0 {
		t.Fatal("queued input was not stored encrypted")
	}
	plain, err := s.openPendingValue(pendingShellNamespace, pending.ID, saved.SealedPending)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.openPendingValue(pendingShellNamespace, "another-job", saved.SealedPending); err == nil {
		t.Fatal("sealed input accepted for a different task")
	}
	var sealed map[string]any
	if err := json.Unmarshal(saved.SealedPending, &sealed); err != nil {
		t.Fatal(err)
	}
	ciphertext, ok := sealed["ciphertext"].(string)
	if !ok || len(ciphertext) < 2 {
		t.Fatal("encrypted input has no ciphertext")
	}
	if ciphertext[0] == 65 {
		ciphertext = "B" + ciphertext[1:]
	} else {
		ciphertext = "A" + ciphertext[1:]
	}
	sealed["ciphertext"] = ciphertext
	tampered, err := json.Marshal(sealed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.openPendingValue(pendingShellNamespace, pending.ID, tampered); err == nil {
		t.Fatal("tampered encrypted input was accepted")
	}
	var decoded pendingShellInput
	if json.Unmarshal(plain, &decoded) != nil || decoded.Arguments["cmd"] != "private-command-sentinel" || decoded.Env["PASSWORD"] != "private-env-sentinel" || len(decoded.SecretValues) != 1 {
		t.Fatal("encrypted queued input did not round-trip")
	}
	firstRevision := saved.Revision
	firstCipher := append([]byte(nil), saved.SealedPending...)
	s.mu.Lock()
	err = s.saveTaskStateLocked(pending.ID)
	s.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	records, err = s.readTaskRecords(pending.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := records.Shell[pending.ID]; got.Revision != firstRevision || !bytes.Equal(got.SealedPending, firstCipher) {
		t.Fatal("unchanged queued input was unnecessarily resealed")
	}
	s.mu.Lock()
	started := &shellJob{ID: "started-1", OwnerID: owner, Server: "haos", ToolName: "shell_exec", Status: "queued", CreatedAt: nowFloat(), Arguments: map[string]any{"cmd": "once-only"}}
	s.shellJobs[started.ID] = started
	err = s.saveTaskStateLocked(started.ID)
	if err == nil {
		started.Status = "running"
		started.StartedAt = nowFloat()
		err = s.saveTaskStateLocked(started.ID)
	}
	s.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	records, err = s.readTaskRecords(started.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(records.Shell[started.ID].SealedPending) != 0 {
		t.Fatal("started task retained a replayable input")
	}
	s.mu.Lock()
	pending.Revision = 0
	err = s.refreshTaskRecordsLocked(pending.ID)
	s.mu.Unlock()
	if err != nil || pending.Arguments["cmd"] != "private-command-sentinel" || pending.pendingUnmaterialized {
		t.Fatal("refresh lost live owner input")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := New(Config{ConfigDir: configDir})
	defer restarted.Close()
	got := restarted.shellJobs[pending.ID]
	if got == nil || got.Status != "queued" || !got.pendingUnmaterialized || !bytes.Equal(got.pendingSealed, firstCipher) {
		t.Fatal("never-dispatched input was not safely quarantined")
	}
	restarted.mu.Lock()
	restarted.shellJobs[pending.ID] = &shellJob{ID: pending.ID}
	err = restarted.refreshTaskRecordsLocked(pending.ID)
	got = restarted.shellJobs[pending.ID]
	restarted.mu.Unlock()
	if err != nil || got == nil || !got.pendingUnmaterialized || !bytes.Equal(got.pendingSealed, firstCipher) {
		t.Fatal("refresh lost quarantined input")
	}
	if len(restarted.shellQueues["haos"]) != 0 {
		t.Fatal("quarantined input was automatically replayed")
	}
	restarted.mu.Lock()
	err = restarted.recoverOrphanedTaskLocked(pending.ID)
	restarted.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "queued" {
		t.Fatal("quarantined input was incorrectly failed")
	}
	if startedRestored := restarted.shellJobs[started.ID]; startedRestored == nil || startedRestored.Status != "running" {
		t.Fatal("started task was not preserved without replay")
	}
}

func TestPendingInputFailsClosedWithoutCipher(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "empty.key")
	// New would generate a usable local key for a missing file.
	if err := os.WriteFile(keyFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s := New(Config{
		ConfigDir:          dir,
		SecretStoreKeyFile: keyFile,
	})
	defer s.Close()
	if !errors.Is(s.secretStoreErr, ErrSecretStoreCorrupt) {
		t.Fatalf("expected an empty local key to be rejected, got %v", s.secretStoreErr)
	}
	s.mu.Lock()
	s.shellJobs["task"] = &shellJob{ID: "task", Server: "haos", Status: "queued", CreatedAt: nowFloat(), Arguments: map[string]any{"cmd": "must-not-write"}}
	err := s.saveTaskStateLocked("task")
	s.mu.Unlock()
	if err == nil {
		t.Fatal("queued task was accepted without a cipher")
	}
	records, readErr := s.readTaskRecords("task")
	if readErr != nil {
		t.Fatal(readErr)
	}
	if _, ok := records.Shell["task"]; ok {
		t.Fatal("unencrypted queued task was persisted")
	}
}

func TestReceiptRedactionNamesOnlyTheTasksOwnVariables(t *testing.T) {
	s := &Server{}
	j := &shellJob{ToolName: "shell_exec", Env: map[string]any{"SYNTHETIC": "private fixture"}, SecretValues: []string{"private fixture"}}
	for _, query := range []string{"", "?task_history=1", "?task_history=1&receipt_redaction=2"} {
		if s.queueReceiptRedaction(j, httptest.NewRequest("GET", "/queue/worker"+query, nil)) != nil {
			t.Fatal("older or unknown worker received a redaction policy")
		}
	}
	req := httptest.NewRequest("GET", "/queue/worker?task_history=1&receipt_redaction=1", nil)
	p := s.queueReceiptRedaction(j, req)
	if p == nil || len(p.EnvNames) != 1 || p.EnvNames[0] != "SYNTHETIC" {
		t.Fatal("policy should contain only the original env name")
	}
	j.SecretValues = append(j.SecretValues, "unbound-private-fixture")
	if s.queueReceiptRedaction(j, req) != nil {
		t.Fatal("incomplete mapping permitted disclosure")
	}
}

func TestReceiptSecretsAreBoundToOneTaskAndDroppedAtTheEnd(t *testing.T) {
	root := t.TempDir()
	vault, err := NewSecretStoreWithStateFile(root, filepath.Join(root, "vault"), filepath.Join(root, "key"), filepath.Join(root, "state.json"), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{secretStore: vault}
	const private = "synthetic-unprinted-dictionary"
	j := &shellJob{ID: "ot1.b3duZXI.job", Status: "running", SecretValues: []string{private}}
	envelope, err := s.sealOriginalReceiptSecrets(j)
	if err != nil || len(envelope) == 0 || bytes.Contains(envelope, []byte(private)) {
		t.Fatal("invalid sealed dictionary")
	}
	j.SecretValues = nil
	if values, err := s.originalReceiptSecrets(j); err != nil || len(values) != 1 || values[0] != private {
		t.Fatal("redaction lost after restart")
	}
	j.ID = "ot1.b3duZXI.different"
	if values, err := s.originalReceiptSecrets(j); err == nil || len(values) != 0 {
		t.Fatal("cipher accepted another job's dictionary")
	}
	j.Status = "completed"
	if envelope, err = s.sealOriginalReceiptSecrets(j); err != nil || len(envelope) != 0 {
		t.Fatal("finished task retained its secret dictionary")
	}
}
