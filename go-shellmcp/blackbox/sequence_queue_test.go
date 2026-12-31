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
	"testing"
	"time"

	shell "github.com/megamen32/gptadmin/go-shellmcp/runtime"
)

// Speak the queue protocol at the embedding boundary, with no sequence opt-in.
func TestExecutorQueueSequenceWithoutOptIn(t *testing.T) {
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
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /queue/fixture/durable-capability":
			fmt.Fprint(w, `{"durable_accept":1}`)
		case "GET /queue/fixture":
			q := r.URL.Query()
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
		case "POST /queue/fixture/accept":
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
		DisableSelfUpdate: true}
	executor := shell.New(cfg)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- executor.ListenAndServeContext(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("executor shutdown: %v", err)
		}
		executor.StopCallbacks()
		_ = executor.Close()
	}()

	deadline := time.After(10 * time.Second)
	select {
	case capabilities := <-polls:
		if capabilities != [2]string{"1", "1"} {
			t.Fatalf("durable queue must advertise sequence-v1 without opt-in, got %q", capabilities)
		}
	case <-deadline:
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
			case <-deadline:
				t.Fatalf("no receipt for %s", job)
			}
		}
		return receipt{}
	}
	operation := "seq1." + strings.Repeat("a", 64) + ".1." + strings.Repeat("b", 64)
	for _, id := range []string{"initial-delivery", "repeat-delivery"} {
		if got := deliver(id, operation); got.Result.Stdout != "done" || got.Error.Code != "" {
			t.Fatalf("%s: unexpected receipt: %+v", id, got)
		}
	}
	conflict := "seq1." + strings.Repeat("a", 64) + ".1." + strings.Repeat("c", 64)
	if got := deliver("conflicting-delivery", conflict); got.Error.Code != "idempotency_conflict" {
		t.Fatalf("same sequence with a different operation ID: %+v", got)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "effect")); err != nil || string(raw) != "x" {
		t.Fatalf("expected one effect, got %q, err=%v", raw, err)
	}
}
