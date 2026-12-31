package mcpclient

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/supervisor"
)

// reopenServer is a real HTTP MCP server with sessions. "hang" answers only
// when the test lets it, "echo" answers at once.
type reopenServer struct {
	*httptest.Server
	sessions, hangs, deletes atomic.Int64
	started                  chan struct{}
	release                  chan struct{}
	refuseDelete             bool
}

func newReopenServer(t *testing.T) *reopenServer {
	t.Helper()
	s := &reopenServer{started: make(chan struct{}, 8), release: make(chan struct{})}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			s.deletes.Add(1)
			if s.refuseDelete {
				w.WriteHeader(http.StatusBadGateway)
			}
			return
		}
		var call struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&call)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case call.Method == "initialize":
			w.Header().Set("Mcp-Session-Id", fmt.Sprintf("session-%d", s.sessions.Add(1)))
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"t","version":"1"}}}`, call.ID)
		case call.Params.Name == "hang":
			s.hangs.Add(1)
			s.started <- struct{}{}
			select {
			case <-s.release:
			case <-r.Context().Done():
				return
			}
			fallthrough
		default:
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":%q}]}}`, call.ID, r.Header.Get("Mcp-Session-Id"))
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *reopenServer) agent() supervisor.Agent {
	return supervisor.Agent{Ref: "child", Enabled: true, Transport: "streamable-http", URL: s.URL, ProtocolVersion: "2025-06-18"}
}

func cancelOneCall(t *testing.T, c *Client, s *reopenServer, ctx context.Context, scope string) {
	t.Helper()
	callCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		_, err := c.CallToolScoped(callCtx, s.agent(), "hang", nil, scope)
		done <- err
	}()
	<-s.started
	cancel()
	if err := <-done; err == nil {
		t.Fatal("cancelled call reported success")
	}
}

// Several cancelled calls in a row must not wear the connection out, and none
// of them may be sent again.
func TestCallAfterCancelledCallOpensNewConnection(t *testing.T) {
	for _, refuse := range []bool{false, true} {
		t.Run(fmt.Sprintf("delete_refused=%v", refuse), func(t *testing.T) {
			s := newReopenServer(t)
			s.refuseDelete = refuse
			c := New()
			defer c.CloseAll()
			scope := strings.Repeat("a", 64)
			ctx := WithReopenedScope(context.Background())
			for i := 1; i <= 3; i++ {
				cancelOneCall(t, c, s, ctx, scope)
				if _, err := c.CallToolScoped(ctx, s.agent(), "echo", nil, scope); err != nil {
					t.Fatalf("round %d: the call after a cancelled one failed: %v", i, err)
				}
			}
			if s.hangs.Load() != 3 {
				t.Fatalf("a cancelled call was replayed: %d", s.hangs.Load())
			}
			deadline := time.Now().Add(5 * time.Second)
			for {
				c.mu.Lock()
				left := len(c.scoped)
				c.mu.Unlock()
				if left == 1 && s.deletes.Load() >= 3 {
					return
				}
				if time.Now().After(deadline) {
					t.Fatalf("failed connections stayed: partitions=%d deletes=%d", left, s.deletes.Load())
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}

func TestCancelledCallLeavesParallelCallAlone(t *testing.T) {
	s := newReopenServer(t)
	c := New()
	defer c.CloseAll()
	scope := strings.Repeat("a", 64)
	ctx := WithReopenedScope(context.Background())
	var parallel sync.WaitGroup
	var parallelErr error
	parallel.Add(1)
	go func() {
		defer parallel.Done()
		_, parallelErr = c.CallToolScoped(ctx, s.agent(), "hang", nil, scope)
	}()
	<-s.started
	cancelOneCall(t, c, s, ctx, scope)
	close(s.release)
	parallel.Wait()
	if parallelErr != nil {
		t.Fatal("a cancelled call broke its neighbour:", parallelErr)
	}
}

// Closing the child still stops calls left on an abandoned connection.
func TestCloseStopsCallsOnAbandonedConnection(t *testing.T) {
	s := newReopenServer(t)
	c := New()
	scope := strings.Repeat("a", 64)
	ctx := WithReopenedScope(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := c.CallToolScoped(ctx, s.agent(), "hang", nil, scope)
		done <- err
	}()
	<-s.started
	cancelOneCall(t, c, s, ctx, scope)
	if err := c.Close("child"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil {
		t.Fatal("call outlived the closed child")
	}
}

// An explicit client session keeps its identity: the client must initialize
// again instead of meeting a different upstream session silently.
func TestExplicitSessionStaysClosedAfterFailure(t *testing.T) {
	s := newReopenServer(t)
	c := New()
	defer c.CloseAll()
	scope := strings.Repeat("a", 64)
	cancelOneCall(t, c, s, context.Background(), scope)
	if _, err := c.CallToolScoped(context.Background(), s.agent(), "echo", nil, scope); err == nil {
		t.Fatal("explicit session was replaced silently")
	}
}
