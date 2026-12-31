package blackbox_test

import (
	"context"
	"encoding/json"
	"fmt"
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

// Speak the queue protocol at the embedding boundary, with no sequence opt-in.
func TestExecutorQueueSequenceWithoutOptIn(t *testing.T) {
	t.Run("replay", func(t *testing.T) { testExecutorQueueSequence(t, 0) })
	t.Run("late_after_restart", func(t *testing.T) { testExecutorQueueSequence(t, time.Second) })
}

func testExecutorQueueSequence(t *testing.T, replayWindow time.Duration) {
	dir := t.TempDir()
	type receipt struct {
		ID     string `json:"id"`
		Result struct {
			Stdout string `json:"stdout"`
		} `json:"result"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	offers := make(chan map[string]any, 1)
	results := make(chan receipt, 8)
	polls := make(chan [2]string, 1)
	acknowledged := make(chan struct{}, 1)
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /queue/fixture/durable-capability":
			fmt.Fprint(w, `{"durable_accept":1}`)
		case "GET /queue/fixture":
			q := r.URL.Query()
			if q.Get("outbox_delivered") == "1" {
				select {
				case acknowledged <- struct{}{}:
				default:
				}
			}
			select {
			case polls <- [2]string{q.Get("operation_sequence_v1"), q.Get("durable_accept")}:
			default:
			}
			select {
			case offer := <-offers:
				_ = json.NewEncoder(w).Encode(offer)
			case <-r.Context().Done():
			case <-time.After(100 * time.Millisecond):
				fmt.Fprint(w, "{}")
			}
		case "POST /queue/fixture/accept", "POST /queue/fixture/progress":
			fmt.Fprint(w, `{"ok":true}`)
		case "POST /queue/fixture/result":
			var got receipt
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
				t.Errorf("decode receipt: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			select {
			case results <- got:
			default:
				t.Error("unexpected receipt flood")
			}
			fmt.Fprint(w, `{"ok":true}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer hub.Close()

	cfg := shell.Config{Name: "fixture", HubURL: hub.URL, QueueEnabled: true, QueueTimeout: 1,
		IdentityDir: filepath.Join(dir, "identity"), OutboxDir: filepath.Join(dir, "out"),
		SpillDir: filepath.Join(dir, "spill"), DefaultCwd: dir, DefaultHome: dir, LogLimit: 1024,
		DisableSelfUpdate: true, ReplayWindow: replayWindow}
	start := func() func() {
		executor := shell.New(cfg)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- executor.ListenAndServeContext(ctx) }()
		return sync.OnceFunc(func() {
			cancel()
			if err := <-done; err != nil {
				t.Errorf("executor shutdown: %v", err)
			}
			executor.StopCallbacksWithin(5 * time.Second)
			if err := executor.Close(); err != nil {
				t.Errorf("executor close: %v", err)
			}
		})
	}
	stop := start()
	defer stop()

	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	select {
	case capabilities := <-polls:
		if capabilities != [2]string{"1", "1"} {
			t.Fatalf("durable queue must advertise sequence-v1 without opt-in, got %q", capabilities)
		}
	case <-deadline.C:
		t.Fatal("executor did not poll queue")
	}
	deliver := func(job, operation string) receipt {
		t.Helper()
		offers <- map[string]any{"id": job, "operation_id": operation, "durable_offer": true,
			"tool_name": "shell_exec", "cwd": dir, "timeout": 3, "cmd": "printf x >> effect; printf done"}
		for {
			select {
			case got := <-results:
				if got.ID == job {
					return got
				}
			case <-deadline.C:
				t.Fatalf("no receipt for %s", job)
			}
		}
		return receipt{}
	}
	operation := "seq1." + strings.Repeat("a", 64) + ".1." + strings.Repeat("b", 64)
	if got := deliver("initial-delivery", operation); got.Result.Stdout != "done" || got.Error.Code != "" {
		t.Fatalf("initial delivery: unexpected receipt: %+v", got)
	}
	if replayWindow == 0 {
		if got := deliver("repeat-delivery", operation); got.Result.Stdout != "done" || got.Error.Code != "" {
			t.Fatalf("repeat delivery: unexpected receipt: %+v", got)
		}
	}
	// A receipt POST alone does not prove that the executor processed the
	// acknowledgment. Wait before restarting with the same identity and journal.
	select {
	case <-acknowledged:
	case <-deadline.C:
		t.Fatal("executor did not acknowledge delivery of the original receipt")
	}
	stop()
	if replayWindow > 0 {
		// Only the expiry scenario shortens the configured replay window.
		time.Sleep(replayWindow)
	}
	stopRestarted := start()
	defer stopRestarted()
	if replayWindow == 0 {
		if got := deliver("delayed-delivery", operation); got.Result.Stdout != "done" || got.Error.Code != "" {
			t.Fatalf("delayed delivery after restart under defaults: %+v", got)
		}
		conflict := "seq1." + strings.Repeat("a", 64) + ".1." + strings.Repeat("c", 64)
		if got := deliver("conflicting-delivery", conflict); got.Error.Code != "idempotency_conflict" {
			t.Fatalf("same sequence with a different operation ID: %+v", got)
		}
	} else {
		if got := deliver("expired-delivery", operation); got.Error.Code != "TOO_OLD" || got.Result.Stdout != "" {
			t.Fatalf("expired delivery disclosed a receipt or failed to retire: %+v", got)
		}
		if got := deliver("retired-delivery", operation); got.Error.Code != "TOO_OLD" || got.Result.Stdout != "" {
			t.Fatalf("retired delivery disclosed a receipt or executed again: %+v", got)
		}
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "effect")); err != nil || string(raw) != "x" {
		t.Fatalf("expected one effect, got %q, err=%v", raw, err)
	}
}
