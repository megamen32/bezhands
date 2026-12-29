package server

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func macApprovalCall(t *testing.T, s *Server, body string) string {
	t.Helper()
	r := httptest.NewRequest("POST", "/mcp", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer fixture")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w.Body.String()
}

// Black box: the tool is listed with its schema and refuses changes without the owner queue.
func TestMacApprovalMCPToolAndOwnerGuard(t *testing.T) {
	s := New(Config{Token: "fixture"})
	defer s.Close()
	var list struct {
		Result struct {
			Tools []struct {
				Name        string         `json:"name"`
				InputSchema map[string]any `json:"inputSchema"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(macApprovalCall(t, s, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)), &list); err != nil {
		t.Fatal(err)
	}
	var schema map[string]any
	for _, tool := range list.Result.Tools {
		if tool.Name == "macos_approval" {
			schema = tool.InputSchema
		}
	}
	if schema == nil {
		t.Fatal("macos_approval is not listed")
	}
	action := schema["properties"].(map[string]any)["action"].(map[string]any)["enum"]
	if !reflect.DeepEqual(action, []any{"status", "set_mode", "run"}) || schema["additionalProperties"] != false {
		t.Fatalf("schema: %v", schema)
	}
	for _, body := range []string{
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"macos_approval","arguments":{"action":"run","reason":"test","argv":["/usr/bin/id"]}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"macos_approval","arguments":{"action":"set_mode","mode":"automatic"}}}`,
	} {
		if out := macApprovalCall(t, s, body); !strings.Contains(out, "owner queue required") {
			t.Fatalf("change without the verified owner queue: %s", out)
		}
	}
	if out := macApprovalCall(t, s, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"macos_approval","arguments":{"action":"status"}}}`); !strings.Contains(out, `installed`) {
		t.Fatalf("status: %s", out)
	}
}

func TestMacApprovalArgs(t *testing.T) {
	for _, tc := range []struct {
		name  string
		args  map[string]any
		owner bool
		want  []string
		err   string
	}{
		{"status needs no owner", map[string]any{"action": "status"}, false, []string{"--mode"}, ""},
		{"run without owner", map[string]any{"action": "run", "reason": "r", "argv": []any{"/usr/bin/id"}}, false, nil, "owner queue required"},
		{"set_mode without owner", map[string]any{"action": "set_mode", "mode": "manual"}, false, nil, "owner queue required"},
		{"set_mode owner", map[string]any{"action": "set_mode", "mode": "automatic"}, true, []string{"--set-mode", "automatic"}, ""},
		{"set_mode bad", map[string]any{"action": "set_mode", "mode": "always"}, true, nil, "expected"},
		{"run owner", map[string]any{"action": "run", "reason": "check", "argv": []any{"/usr/bin/id", "-u"}}, true, []string{"--owner-request", "--reason", "check", "--", "/usr/bin/id", "-u"}, ""},
		{"run relative", map[string]any{"action": "run", "reason": "check", "argv": []any{"id"}}, true, nil, "absolute"},
		{"run blank reason", map[string]any{"action": "run", "reason": " ", "argv": []any{"/usr/bin/id"}}, true, nil, "expected"},
		{"run extra field", map[string]any{"action": "run", "reason": "r", "argv": []any{"/usr/bin/id"}, "owner": true}, true, nil, "expected"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := approvalArgs(tc.args, tc.owner)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err = %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}
