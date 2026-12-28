package mcpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/supervisor"
)

func TestCommandOnConnectedSession(t *testing.T) {
	const command = "make private-input-sentinel"
	var logs bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&logs)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     any
			Method string
			Params map[string]any
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		var result any
		switch request.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "fixture")
			result = map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{}}
		case "notifications/initialized":
			w.WriteHeader(202)
			return
		case "tools/list":
			result = map[string]any{"tools": []any{}}
		case "tools/call":
			if r.Header.Get("Mcp-Session-Id") != "fixture" || request.Params["name"] != "resource_command" || request.Params["arguments"].(map[string]any)["command"] != command {
				t.Error("incorrect session or command")
			}
			result = map[string]any{"structuredContent": map[string]any{"warnings": []string{"busy"}}}
		default:
			t.Error(request.Method)
		}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
	}))
	defer upstream.Close()
	client := New()
	agent := supervisor.Agent{Enabled: true, Ref: "fixture", Transport: "streamable-http", URL: upstream.URL, ProtocolVersion: "legacy"}
	call := func() map[string]any {
		return client.CallConnected(context.Background(), agent, "resource_command", map[string]any{"command": command})
	}
	if call() != nil {
		t.Fatal("opened a disconnected child")
	}
	if _, err := client.ListTools(context.Background(), agent); err != nil {
		t.Fatal(err)
	}
	if call()["structuredContent"] == nil || strings.Contains(logs.String(), command) {
		t.Fatal("missing reply or logged command")
	}
}
