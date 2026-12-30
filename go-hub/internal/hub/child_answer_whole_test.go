package hub

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

// bigChildAnswer is one tools/call result of a child server: about five
// megabytes of text, a PNG-sized image and structuredContent together.
func bigChildAnswer(t *testing.T) map[string]any {
	t.Helper()
	image := make([]byte, 3<<19)
	if _, err := rand.Read(image); err != nil {
		t.Fatal(err)
	}
	line := "строка отчёта\twith \"quotes\", <tags> & a line break\n"
	rows := make([]any, 0, 4000)
	for i := range 4000 {
		rows = append(rows, map[string]any{"id": i, "name": fmt.Sprintf("row %d", i), "ok": i%2 == 0, "share": 0.25})
	}
	return map[string]any{
		"resultType": "complete",
		"content": []any{
			map[string]any{"type": "text", "text": strings.Repeat(line, (2<<20)/len(line))},
			map[string]any{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(image)},
		},
		"structuredContent": map[string]any{"rows": rows, "notes": strings.Repeat("ж", 512<<10), "nested": map[string]any{"empty": []any{}, "none": nil}},
		"isError":           false,
		"_meta":             map[string]any{"example.org/trace": "child-own-field"},
	}
}

func decodedJSON(t *testing.T, data []byte) any {
	t.Helper()
	var out any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&out); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	return out
}

// rpcAnswer reads the JSON-RPC answer from a plain JSON body or from the last
// message of an event stream.
func rpcAnswer(t *testing.T, contentType string, body []byte) map[string]any {
	t.Helper()
	if !strings.HasPrefix(contentType, "text/event-stream") {
		return mapValue(decodedJSON(t, body))
	}
	for _, event := range bytes.Split(body, []byte("\n\n")) {
		_, data, found := bytes.Cut(event, []byte("data: "))
		if !found {
			continue
		}
		if message := mapValue(decodedJSON(t, data)); message["id"] != nil {
			return message
		}
	}
	t.Fatalf("event stream has no answer: %.300s", body)
	return nil
}

// A child answer goes to the client as it is: the same bytes reach a client
// that reads an event stream and one that does not, also when the child
// answers after the hub's ordinary relay wait instead of becoming a job number.
func TestChildAnswerReachesEveryClientWhole(t *testing.T) {
	child := bigChildAnswer(t)
	childJSON, err := json.Marshal(child)
	if err != nil {
		t.Fatal(err)
	}
	want := decodedJSON(t, childJSON)
	envelope, _ := json.Marshal(map[string]any{
		"resultType":        "complete",
		"content":           []any{map[string]any{"type": "text", "text": "Child MCP tool completed"}},
		"structuredContent": map[string]any{"ref": "Reports", "name": "report", "result": child},
	})
	for _, stream := range []bool{false, true} {
		t.Run(map[bool]string{false: "client without stream", true: "client with stream"}[stream], func(t *testing.T) {
			s := New(Config{CtlToken: "ctl", ShellToken: "shell", DefaultTimeout: 100 * time.Millisecond, PollMaxTimeout: time.Second})
			defer s.Close()
			s.mu.Lock()
			s.agents["shell:lab-host"] = &Agent{
				AgentID: "shell:lab-host", Name: "Shell: lab-host", Kind: "virtual_shell", Status: "online",
				Meta: map[string]any{"mcp_agents": []any{map[string]any{"ref": "Reports", "name": "Reports", "transport": "stdio", "enabled": true}}},
			}
			s.mu.Unlock()

			meta := `{}`
			if stream {
				meta = `{"progressToken":"p1"}`
			}
			call := httptest.NewRequest(http.MethodPost, "/server/reports/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"report","arguments":{},"_meta":`+meta+`}}`))
			call.Header.Set("Authorization", "Bearer ctl")
			call.Header.Set("Accept", "application/json, text/event-stream")
			answer := httptest.NewRecorder()
			done := make(chan struct{})
			go func() {
				defer close(done)
				s.Handler().ServeHTTP(answer, call)
			}()

			poll := httptest.NewRequest(http.MethodGet, "/queue/lab-host?timeout=1", nil)
			poll.Header.Set("Authorization", "Bearer shell")
			polled := httptest.NewRecorder()
			s.Handler().ServeHTTP(polled, poll)
			job := mapValue(decodedJSON(t, polled.Body.Bytes()))
			jobID := firstString(job, "id")
			if jobID == "" || job["tool_name"] != "mcp_call" {
				t.Fatalf("executor got %d %.300s", polled.Code, polled.Body.String())
			}
			post := func(path, body string) {
				request := httptest.NewRequest(http.MethodPost, "/queue/lab-host/"+path, strings.NewReader(body))
				request.Header.Set("Authorization", "Bearer shell")
				response := httptest.NewRecorder()
				s.Handler().ServeHTTP(response, request)
				if response.Code != http.StatusOK {
					t.Fatalf("%s: %d %.300s", path, response.Code, response.Body.String())
				}
			}
			if stream {
				post("progress", `{"id":"`+jobID+`","partial":{"parts":[{"message":"half of the report","progress":1}]}}`)
			}
			// The child is slower than the hub's ordinary relay wait.
			time.Sleep(300 * time.Millisecond)
			receipt := `{"id":"` + jobID + `","result":` + string(envelope) + `}`
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			post("result", receipt)
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("the client got no answer")
			}
			runtime.ReadMemStats(&after)

			// Headers as the client saw them: those sent with the status line.
			contentType := answer.Result().Header.Get("Content-Type")
			if stream != strings.HasPrefix(contentType, "text/event-stream") {
				t.Fatalf("stream=%v but Content-Type %q", stream, contentType)
			}
			if stream && !strings.Contains(answer.Body.String(), "half of the report") {
				t.Fatalf("the stream client did not get the part: %.300s", answer.Body.String())
			}
			message := rpcAnswer(t, contentType, answer.Body.Bytes())
			if message["error"] != nil {
				t.Fatalf("the client got an error instead of the answer: %.500v", message["error"])
			}
			if got := message["result"]; !reflect.DeepEqual(got, want) {
				gotJSON, _ := json.Marshal(got)
				t.Fatalf("the answer changed on the way: %d bytes sent by the child, %d bytes received; received starts %.300s", len(childJSON), len(gotJSON), gotJSON)
			}
			allocated := after.TotalAlloc - before.TotalAlloc
			t.Logf("answer %d bytes; hub allocated %d bytes (%.1fx) from the executor receipt to the client answer", len(childJSON), allocated, float64(allocated)/float64(len(childJSON)))
			if allocated > 24*uint64(len(childJSON)) {
				t.Fatalf("hub allocated %d bytes to pass a %d-byte answer", allocated, len(childJSON))
			}
		})
	}
}
