package remotemcp

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// upstream is an MCP server that counts what it really executed.
type upstream struct {
	calls   atomic.Int64
	respond func(w http.ResponseWriter, tool string) bool // true: it answered itself
}

func (u *upstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer sample-token" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var request struct {
		ID     any    `json:"id"`
		Method string `json:"method"`
		Params struct {
			Name string `json:"name"`
		} `json:"params"`
	}
	_ = json.NewDecoder(r.Body).Decode(&request)
	result := map[string]any{}
	switch request.Method {
	case "initialize":
		result = map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{}, "serverInfo": map[string]any{"name": "sample", "version": "1"}}
	case "tools/list":
		result = map[string]any{"tools": []any{map[string]any{"name": "add", "inputSchema": map[string]any{"type": "object"}}}}
	case "tools/call":
		u.calls.Add(1)
		if u.respond != nil && u.respond(w, request.Params.Name) {
			return
		}
		result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "seen sample-token"}}}
	case "notifications/initialized":
		w.WriteHeader(http.StatusAccepted)
		return
	default:
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
}

func target(url string) Server {
	return Server{Name: "sample", URL: url, Headers: map[string]string{"Authorization": "Bearer sample-token"}}
}

func shortContext(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestCallAnswersAndHidesTheHeader(t *testing.T) {
	up := &upstream{}
	server := httptest.NewServer(up)
	defer server.Close()
	pool := New(nil)
	defer pool.Close()
	tools, err := pool.Tools(shortContext(t), target(server.URL))
	if err != nil || len(tools) != 1 || tools[0]["name"] != "add" {
		t.Fatalf("tools=%v err=%v", tools, err)
	}
	outcome := pool.Call(shortContext(t), target(server.URL), "add", map[string]any{"by": 1}, nil)
	raw, _ := json.Marshal(outcome.Result)
	if outcome.Err != nil || outcome.State != Answered || up.calls.Load() != 1 || strings.Contains(string(raw), "sample-token") {
		t.Fatalf("outcome=%+v calls=%d", outcome, up.calls.Load())
	}
}

// What decides about trying another node is whether the call left this one.
func TestCallTellsWhetherItLeft(t *testing.T) {
	hijack := func(w http.ResponseWriter, _ string) bool {
		conn, _, _ := w.(http.Hijacker).Hijack()
		_ = conn.Close()
		return true
	}
	status := func(code int) func(http.ResponseWriter, string) bool {
		return func(w http.ResponseWriter, _ string) bool { w.WriteHeader(code); return true }
	}
	for name, c := range map[string]struct {
		respond func(http.ResponseWriter, string) bool
		want    State
	}{
		"answer lost after execution": {hijack, Unknown},
		"gateway gave up":             {status(http.StatusBadGateway), Unknown},
		"gateway timed out":           {status(http.StatusRequestTimeout), Unknown},
		"client seemed gone":          {status(499), Unknown},
		"server refused":              {status(http.StatusForbidden), Answered},
	} {
		t.Run(name, func(t *testing.T) {
			up := &upstream{respond: c.respond}
			server := httptest.NewServer(up)
			defer server.Close()
			pool := New(nil)
			defer pool.Close()
			outcome := pool.Call(shortContext(t), target(server.URL), "add", nil, nil)
			if outcome.Err == nil || outcome.State != c.want || up.calls.Load() != 1 {
				t.Fatalf("outcome=%+v calls=%d", outcome, up.calls.Load())
			}
		})
	}
	t.Run("nobody listens", func(t *testing.T) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		address := listener.Addr().String()
		_ = listener.Close()
		pool := New(nil)
		defer pool.Close()
		if outcome := pool.Call(shortContext(t), target("http://"+address), "add", nil, nil); outcome.Err == nil || outcome.State != NotSent {
			t.Fatalf("outcome=%+v", outcome)
		}
	})
	// A session was open, then the server went away between two calls.
	t.Run("gone between calls", func(t *testing.T) {
		up := &upstream{}
		server := httptest.NewServer(up)
		pool := New(nil)
		defer pool.Close()
		if first := pool.Call(shortContext(t), target(server.URL), "add", nil, nil); first.Err != nil {
			t.Fatal(first.Err)
		}
		server.Close()
		// Until the client has seen the connection close, "unknown" is the only
		// honest answer; it sees it at once, but not in the same instant.
		time.Sleep(100 * time.Millisecond)
		if outcome := pool.Call(shortContext(t), target(server.URL), "add", nil, nil); outcome.Err == nil || outcome.State != NotSent || up.calls.Load() != 1 {
			t.Fatalf("outcome=%+v calls=%d", outcome, up.calls.Load())
		}
	})
}

// A broken call must not leave the server unreachable for the next one.
func TestCallAfterALostAnswerOpensAgain(t *testing.T) {
	broken := atomic.Bool{}
	broken.Store(true)
	up := &upstream{respond: func(w http.ResponseWriter, _ string) bool {
		if !broken.Swap(false) {
			return false
		}
		conn, _, _ := w.(http.Hijacker).Hijack()
		_ = conn.Close()
		return true
	}}
	server := httptest.NewServer(up)
	defer server.Close()
	pool := New(nil)
	defer pool.Close()
	if first := pool.Call(shortContext(t), target(server.URL), "add", nil, nil); first.State != Unknown {
		t.Fatalf("first=%+v", first)
	}
	if second := pool.Call(shortContext(t), target(server.URL), "add", nil, nil); second.Err != nil || up.calls.Load() != 2 {
		t.Fatalf("second=%+v calls=%d", second, up.calls.Load())
	}
}

func TestSessionsAreBoundedAndSplitByScope(t *testing.T) {
	server := httptest.NewServer(&upstream{})
	defer server.Close()
	pool := New(nil)
	defer pool.Close()
	for i := range maxSessions + 5 {
		s := target(server.URL)
		s.Scope = string(rune('a'+i%26)) + string(rune('a'+i/26))
		if outcome := pool.Call(shortContext(t), s, "add", nil, nil); outcome.Err != nil {
			t.Fatal(outcome.Err)
		}
	}
	if got := len(pool.sessions); got != maxSessions {
		t.Fatalf("sessions=%d", got)
	}
}
