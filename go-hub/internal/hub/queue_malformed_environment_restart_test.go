package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	shell "github.com/megamen32/gptadmin/go-shellmcp/runtime"
)

type queueRecoveryLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *queueRecoveryLog) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(b)
}
func (l *queueRecoveryLog) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

func TestDurableShellQueueIsolatesMalformedStoredEnvironmentAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	const fixtureValue = "synthetic-protected-env-canary"
	token := strings.Repeat("t", 32)
	hc := Config{ConfigDir: filepath.Join(dir, "hub"), CtlToken: strings.Repeat("c", 32), AdminPassword: "fixture-admin", DefaultTimeout: 10 * time.Second, PollMaxTimeout: time.Second}
	cfg := shell.Config{Name: "local-queue-fixture", Token: token, IdentityDir: filepath.Join(dir, "identity"), OutboxDir: filepath.Join(dir, "outbox"), SpillDir: filepath.Join(dir, "spill"), DefaultCwd: dir, DefaultHome: dir, QueueEnabled: true, Mode: "long_poll", QueueTimeout: 1, QueueRetry: time.Second, ExecTimeout: 5, DisableSelfUpdate: true}
	logger := new(queueRecoveryLog)
	previous := log.Writer()
	log.SetOutput(logger)
	defer log.SetOutput(previous)
	defer func() {
		if t.Failed() {
			captured := logger.String()
			t.Logf("bounded evidence: exact_native_env_object_decode=%t queue_recovery_error=%t poll_failed=%t authentication_failure=%t",
				strings.Contains(captured, "QueueJob.env.BEZ_ADMIN_PASSWORD") && strings.Contains(captured, "object") && strings.Contains(captured, "string"),
				strings.Contains(captured, "queued shell recovery failed"),
				strings.Contains(captured, "queue poll failed"),
				strings.Contains(captured, "unauthorized"))
		}
	}()

	first := New(hc)
	seed := shell.New(cfg)
	name, pin, err := seed.LocalIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if err = first.RegisterLocalExecutor(name, pin, token); err != nil {
		t.Fatal(err)
	}
	seed.Close()
	ids := []string{"fixture-queue-before", "fixture-queue-malformed", "fixture-queue-after"}
	first.mu.Lock()
	owner, err := first.ensureTaskOwnerLocked()
	if err == nil {
		for i, id := range ids {
			env := map[string]any{"FIXTURE_ORDINARY": "safe-value"}
			if i == 1 {
				env["BEZ_ADMIN_PASSWORD"] = map[string]any{"type": "resource", "value": fixtureValue}
			}
			// This is a trusted synthetic storage fixture, not delivery via ingress.
			first.shellJobs[id] = &shellJob{ID: id, OwnerID: owner, Server: name, ToolName: "shell_exec", Status: "queued", CreatedAt: nowFloat() + float64(i)/1000, Cwd: dir, Cmd: "printf '%s\n' " + id + " >> effects", Arguments: map[string]any{"timeout": 3}, Env: env}
		}
		err = first.saveTaskStateLocked(ids...)
	}
	first.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	stored, err := first.readTaskRecords(ids...)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if len(stored.Shell[id].SealedPending) == 0 || bytes.Contains(stored.Shell[id].SealedPending, []byte(fixtureValue)) {
			t.Fatalf("fixture was not preserved as protected queued work: %s", id)
		}
	}
	if err = first.Close(); err != nil {
		t.Fatal(err)
	}

	second := New(hc)
	defer second.Close()
	wire := httptest.NewServer(second.Handler())
	defer wire.Close()
	cfg.HubURL = wire.URL
	worker := shell.New(cfg)
	if err = second.RegisterLocalExecutor(name, pin, token); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- worker.ListenAndServeContext(ctx) }()
	shut := func() { stop(); <-done; worker.StopCallbacks(); worker.Close() }
	stopped := false
	defer func() {
		if !stopped {
			shut()
		}
	}()

	read := func(origin, id string) (map[string]any, error) {
		req, err := http.NewRequest(http.MethodGet, origin+"/mcp-relay/job/"+id+"?detail=full", nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+hc.CtlToken)
		resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		var body map[string]any
		if err = json.NewDecoder(resp.Body).Decode(&body); err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("read %s: HTTP %d", id, resp.StatusCode)
		}
		encoded, _ := json.Marshal(body)
		if bytes.Contains(encoded, []byte(fixtureValue)) {
			return nil, fmt.Errorf("receipt exposed synthetic protected input")
		}
		return body, nil
	}
	states := make([]string, len(ids))
	var receipts [3]map[string]any
	deadline := time.Now().Add(8 * time.Second)
	for {
		for i, id := range ids {
			receipts[i], err = read(wire.URL, id)
			if err != nil {
				if timeout, ok := err.(interface{ Timeout() bool }); ok && timeout.Timeout() {
					states[i] = "read-timeout"
					continue
				}
				t.Fatal(err)
			}
			states[i] = firstString(receipts[i], "status")
		}
		if states[0] == "completed" && states[1] == "failed" && states[2] == "completed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("persisted queue did not isolate invalid record: before=%s invalid=%s after=%s", states[0], states[1], states[2])
		}
		time.Sleep(40 * time.Millisecond)
	}
	bad := mapValue(receipts[1]["error"])
	if bad["code"] != "queue_invalid_env" || bad["executed"] != false {
		t.Fatalf("missing explicit safe failure receipt: expected_category=%t not_executed=%t", bad["code"] == "queue_invalid_env", bad["executed"] == false)
	}
	contents, err := os.ReadFile(filepath.Join(dir, "effects"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(string(contents)); len(got) != 2 || !strings.Contains(string(contents), ids[0]) || !strings.Contains(string(contents), ids[2]) || strings.Contains(string(contents), ids[1]) {
		t.Fatal("healthy commands must execute once each; malformed command must not execute")
	}
	logs := logger.String()
	// The public per-task receipt identifies the rejected job; the operator
	// log intentionally reports only the rejection category, not job inputs.
	if strings.Contains(logs, fixtureValue) || !strings.Contains(logs, "queue_invalid_env") {
		t.Fatal("missing safe rejection category or protected input leaked")
	}
	shut()
	stopped = true
	if err = second.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := New(hc)
	defer reopened.Close()
	readback := httptest.NewServer(reopened.Handler())
	defer readback.Close()
	for i, id := range ids {
		after, e := read(readback.URL, id)
		if e != nil || firstString(after, "status") != states[i] {
			t.Fatalf("receipt changed on second restart: %s (%v)", id, e)
		}
		if i == 1 && mapValue(after["error"])["code"] != bad["code"] {
			t.Fatal("isolated failure receipt did not survive second restart")
		}
	}
}
