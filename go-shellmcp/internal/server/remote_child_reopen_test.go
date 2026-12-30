package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A remote child whose server confirms no close: each connection has a number,
// "hang" waits for the caller to leave.
func remoteChild(t *testing.T) (*Server, chan struct{}) {
	t.Helper()
	var sessions atomic.Int64
	hanging := make(chan struct{}, 1)
	child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		var call struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&call)
		result := map[string]any{"content": []any{map[string]any{"type": "text", "text": r.Header.Get("Mcp-Session-Id")}}}
		switch call.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", fmt.Sprintf("connection-%d", sessions.Add(1)))
			result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "echo", "inputSchema": map[string]any{"type": "object"}}, map[string]any{"name": "hang", "inputSchema": map[string]any{"type": "object"}}}}
		}
		if call.Params.Name == "hang" {
			hanging <- struct{}{}
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": call.ID, "result": result})
	}))
	t.Cleanup(child.Close)
	dir := t.TempDir()
	s := New(Config{MCPConfig: filepath.Join(dir, "mcp.json"), IdentityDir: dir, SpillDir: dir, OutboxDir: filepath.Join(dir, "outbox")})
	t.Cleanup(func() { s.Close() })
	if _, err := s.mcpManage(map[string]any{"action": "upsert", "config": map[string]any{"ref": "child", "transport": "streamable-http", "url": child.URL, "protocol_version": "2025-06-18", "enabled": true}}); err != nil {
		t.Fatal(err)
	}
	return s, hanging
}

func callRemoteChild(ctx context.Context, s *Server, tool, scope string) (string, error) {
	args := map[string]any{"ref": "child", "name": tool, "arguments": map[string]any{}}
	if scope != "" {
		args["_connection_scope"], args["_connection_reopen"] = scope, true
		args["_connection_instance"] = s.mcpConnectionInstance("child")
		args["_connection_expires_at"] = time.Now().Add(time.Minute).UnixMilli()
	}
	result, err := s.callMCPTool(ctx, "mcp_call", args)
	return fmt.Sprint(result), err
}

func TestPersonalRemoteChildAnswersAfterCancelledCall(t *testing.T) {
	s, hanging := remoteChild(t)
	scope := strings.Repeat("a", 64)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := callRemoteChild(ctx, s, "hang", scope)
		done <- err
	}()
	<-hanging
	cancel()
	if err := <-done; err == nil {
		t.Fatal("cancelled call reported success")
	}
	if got, err := callRemoteChild(context.Background(), s, "echo", scope); err != nil || !strings.Contains(got, "connection-2") {
		t.Fatalf("got=%s err=%v", got, err)
	}
}

func TestRestartAndDisableDropRemoteConnection(t *testing.T) {
	s, _ := remoteChild(t)
	expect := func(want string) {
		t.Helper()
		if got, err := callRemoteChild(context.Background(), s, "echo", ""); err != nil || !strings.Contains(got, want) {
			t.Fatalf("want=%s got=%s err=%v", want, got, err)
		}
	}
	manage := func(action string) {
		t.Helper()
		if _, err := s.mcpManage(map[string]any{"action": action, "ref": "child"}); err != nil {
			t.Fatal(action, err)
		}
	}
	expect("connection-1")
	manage("restart")
	expect("connection-2")
	manage("disable")
	if _, err := callRemoteChild(context.Background(), s, "echo", ""); err == nil {
		t.Fatal("disabled child answered")
	}
	manage("enable")
	expect("connection-3")
}
