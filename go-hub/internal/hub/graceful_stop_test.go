package hub

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// stoppingNode serves on a listener that, as under systemd, another process
// holds too: a connection nobody accepts is not refused, it waits.
type stoppingNode struct {
	*Server
	url  string
	stop func()
	done chan error
}

func startStoppingNode(t *testing.T, grace time.Duration, executorStop func()) stoppingNode {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	held, err := listener.(*net.TCPListener).File()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { held.Close() })
	s := New(Config{Addr: listener.Addr().String(), ConfigDir: t.TempDir(), OutputDir: t.TempDir(), CtlToken: "fixture-owner", ShutdownGrace: grace, ActionSyncWait: 30 * time.Second})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	node := stoppingNode{Server: s, url: "http://" + listener.Addr().String(), stop: cancel, done: make(chan error, 1)}
	activated := s.EnableNodeHandoff(listener)
	go func() {
		node.done <- s.ServeWithExecutor(ctx, activated, func(http.Handler) func() { return executorStop })
	}()
	for deadline := time.Now().Add(5 * time.Second); node.livez() != http.StatusOK; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("node did not start")
		}
	}
	return node
}

// livez is a new visitor behind a proxy that gives up after two seconds.
func (n stoppingNode) livez() int {
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	response, err := client.Get(n.url + "/livez")
	if err != nil {
		return 0
	}
	response.Body.Close()
	return response.StatusCode
}

func (n stoppingNode) handoff(t *testing.T) {
	t.Helper()
	r, _ := http.NewRequest(http.MethodPost, n.url+"/admin/api/node/handoff", strings.NewReader(`{"action":"begin","operation_id":"graceful-stop"}`))
	r.Header.Set("Authorization", "Bearer fixture-owner")
	response, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("handoff: %s", response.Status)
	}
}

func (n stoppingNode) wait(t *testing.T, limit time.Duration) {
	t.Helper()
	began := time.Now()
	select {
	case err := <-n.done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(limit):
		t.Fatalf("the node still stops after %s", time.Since(began).Round(time.Second))
	}
}

func TestPlannedStopKeepsTheEntranceOpen(t *testing.T) {
	for name, planned := range map[string]bool{"after a handoff": true, "without one": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// A command without a worker of its own runs on for four seconds.
			node := startStoppingNode(t, 12*time.Second, func() { time.Sleep(4 * time.Second) })
			if planned {
				node.handoff(t)
			}
			node.stop()
			for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
				if status := node.livez(); status != http.StatusOK {
					t.Fatalf("a new visitor got %d while the node stops", status)
				}
			}
			node.wait(t, 5*time.Second)
		})
	}
}

// A call that came over the link while the listener was already paused used to
// hold the stop for forty seconds: the node waited for an answer from itself.
func TestPlannedStopAnswersCallsFromTheWriter(t *testing.T) {
	for name, stopFirst := range map[string]bool{"call before the stop": false, "call after the stop": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			executorStopping := make(chan struct{})
			node := startStoppingNode(t, 12*time.Second, func() { close(executorStopping) })
			accepted := make(chan *websocket.Conn, 1)
			writer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ws, err := websocket.Accept(w, r, nil)
				if err == nil {
					accepted <- ws
					<-r.Context().Done()
				}
			}))
			defer writer.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			link, _, err := websocket.Dial(ctx, writer.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			node.membershipDone.Add(1)
			go func() {
				defer node.membershipDone.Done()
				linkCtx, cancel := context.WithCancel(ctx)
				defer cancel()
				go func() { <-node.membershipStop; cancel() }()
				node.nodeConnServeLoop(linkCtx, link)
			}()
			ws := <-accepted
			call, _ := json.Marshal(nodeConnFrame{Op: "call", ID: "one", Endpoint: "/mcp-relay/call", Auth: "Bearer fixture-owner",
				Body: []byte(`{"target":"hub","tool":"node_status","arguments":{}}`)})
			node.handoff(t)
			if stopFirst {
				node.stop()
				<-executorStopping
			}
			if err := ws.Write(ctx, websocket.MessageText, call); err != nil && !stopFirst {
				t.Fatal(err)
			}
			if !stopFirst {
				time.Sleep(100 * time.Millisecond)
				node.stop()
			}
			answered := make(chan nodeConnFrame, 1)
			go func() {
				var frame nodeConnFrame
				if _, data, err := ws.Read(ctx); err == nil {
					_ = json.Unmarshal(data, &frame)
				}
				answered <- frame
			}()
			node.wait(t, 5*time.Second)
			if frame := <-answered; !stopFirst && (frame.ID != "one" || frame.Status == http.StatusBadGateway) {
				t.Fatalf("the accepted call was lost: %+v", frame)
			}
		})
	}
}

var localIdentity = map[string]string{"server_id": "local-id", "public_key": "local-key", "fingerprint": "local-fingerprint"}

func (n stoppingNode) command(cmd string) <-chan map[string]any {
	result := make(chan map[string]any, 1)
	go func() {
		var answer map[string]any
		body, _ := json.Marshal(map[string]any{"target": "shell:local", "tool": "shell_exec", "arguments": map[string]any{"cmd": cmd}, "background": false, "timeout": 30})
		r, _ := http.NewRequest(http.MethodPost, n.url+"/mcp-relay/call", strings.NewReader(string(body)))
		r.Header.Set("Authorization", "Bearer fixture-owner")
		if response, err := http.DefaultClient.Do(r); err == nil {
			_ = json.NewDecoder(response.Body).Decode(&answer)
			response.Body.Close()
		}
		result <- answer
	}()
	return result
}

// takeCommand is one poll of the embedded executor.
func (n stoppingNode) takeCommand(ctx context.Context) string {
	query := url.Values{"timeout": {"10"}, "task_history": {"1"}, "protected_output": {"1"}, "local_filter": {"1"}, "durable_accept": {"1"}}
	for key, value := range localIdentity {
		query.Set(key, value)
	}
	r := httptest.NewRequest(http.MethodGet, "/queue/local?"+query.Encode(), nil).WithContext(context.WithValue(ctx, embeddedQueueKey{}, true))
	r.Header.Set("Authorization", "Bearer "+strings.Repeat("t", 32))
	w := httptest.NewRecorder()
	n.Handler().ServeHTTP(w, r)
	var job map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &job)
	if id := firstString(job, "id"); id != "" {
		accept := httptest.NewRequest(http.MethodPost, "/queue/local/accept", strings.NewReader(`{"id":"`+id+`"}`))
		accept.Header = r.Header
		n.Handler().ServeHTTP(httptest.NewRecorder(), accept)
	}
	return firstString(job, "cmd")
}

func TestPlannedStopNamesTheTaskThatGoesOn(t *testing.T) {
	node := startStoppingNode(t, 3*time.Second, func() {})
	if err := node.RegisterLocalExecutor("local", localIdentity, strings.Repeat("t", 32)); err != nil {
		t.Fatal(err)
	}
	result := node.command("sleep 60")
	if cmd := node.takeCommand(context.Background()); cmd != "sleep 60" {
		t.Fatalf("the executor got %q", cmd)
	}
	node.stop()
	select {
	case answer := <-result:
		if answer["status"] != "running" || firstString(answer, "job_id") == "" {
			t.Fatalf("the caller cannot find its task again: %v", answer)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("the caller still waits")
	}
	node.wait(t, 3*time.Second)
}

// A command nobody took lives only in this process. Its caller used to get a
// task ID that no node knew a moment later.
func TestPlannedStopRefusesTheCommandThatDidNotStart(t *testing.T) {
	stopping, finish := make(chan struct{}), make(chan struct{})
	node := startStoppingNode(t, 3*time.Second, func() { close(stopping); <-finish })
	if err := node.RegisterLocalExecutor("local", localIdentity, strings.Repeat("t", 32)); err != nil {
		t.Fatal(err)
	}
	waiting := node.command("before the stop")
	time.Sleep(200 * time.Millisecond)
	node.stop()
	<-stopping
	late := node.command("while the executor stops")
	refused := func(name string, result <-chan map[string]any) {
		t.Helper()
		select {
		case answer := <-result:
			if answer["status"] != "failed" || answer["executed"] != false || answer["retryable"] != true || firstString(answer, "job_id") != "" {
				t.Errorf("%s: %v", name, answer)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%s: the caller still waits", name)
		}
	}
	refused("late", late)
	close(finish)
	refused("waiting", waiting)
	node.wait(t, 5*time.Second)
}

// While the stop waits for an earlier request, the entrance is open again. What
// comes in then must still reach the executor.
func TestPlannedStopRunsTheCommandsItAccepted(t *testing.T) {
	ctx, stopExecutor := context.WithCancel(context.Background())
	defer stopExecutor()
	taken := make(chan string, 8)
	node := startStoppingNode(t, 12*time.Second, stopExecutor)
	if err := node.RegisterLocalExecutor("local", localIdentity, strings.Repeat("t", 32)); err != nil {
		t.Fatal(err)
	}
	go func() {
		for ctx.Err() == nil {
			if cmd := node.takeCommand(ctx); cmd != "" {
				taken <- cmd
			}
			// The executor is busy between two polls.
			select {
			case <-ctx.Done():
			case <-time.After(400 * time.Millisecond):
			}
		}
	}()
	// An earlier request: its body ends well after the entrance has reopened.
	earlier, err := net.Dial("tcp", strings.TrimPrefix(node.url, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer earlier.Close()
	if _, err := earlier.Write([]byte("POST /mcp-relay/call HTTP/1.1\r\nHost: node\r\nAuthorization: Bearer fixture-owner\r\nContent-Length: 2\r\n\r\n{")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	node.handoff(t)
	node.stop()
	time.Sleep(stopQuiet + 300*time.Millisecond)
	first, second := node.command("first"), node.command("second")
	time.Sleep(50 * time.Millisecond)
	if _, err := earlier.Write([]byte("}")); err != nil {
		t.Fatal(err)
	}
	for _, result := range []<-chan map[string]any{first, second} {
		if answer := <-result; answer["status"] != "running" || firstString(answer, "job_id") == "" {
			t.Errorf("answer: %v", answer)
		}
	}
	node.wait(t, 8*time.Second)
	if len(taken) != 2 {
		t.Fatalf("the executor took %d of 2 accepted commands", len(taken))
	}
}

func TestActiveRequestsWaitsOnlyForEarlierOnes(t *testing.T) {
	early, late := &net.TCPConn{}, &net.UDPConn{}
	var active activeRequests
	active.observe(early, http.StateActive)
	finished := active.finished()
	active.observe(late, http.StateActive)
	select {
	case <-finished:
		t.Fatal("a request in progress was not waited for")
	default:
	}
	active.observe(early, http.StateIdle)
	active.observe(early, http.StateActive)
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("a later request holds the stop")
	}
}

func TestExecutorGrace(t *testing.T) {
	now := time.Now()
	for _, test := range []struct {
		name        string
		grace, used time.Duration
		began       bool
		want        time.Duration
	}{
		{"no grace cancels at once", 0, time.Second, true, 0},
		{"not a planned stop", 70 * time.Second, 0, false, 70 * time.Second},
		{"what the requests left", 70 * time.Second, 20 * time.Second, true, 45 * time.Second},
		{"nothing left", 10 * time.Second, 20 * time.Second, true, time.Millisecond},
	} {
		began := int64(0)
		if test.began {
			began = now.Add(-test.used).UnixNano()
		}
		if got := ExecutorGrace(test.grace, began, now); got != test.want {
			t.Errorf("%s: %s, want %s", test.name, got, test.want)
		}
	}
}

// A poll that was accepted before the stop but began to wait just after its
// signal held the stop until the client gave up.
func TestPollThatMissedTheStopSignalDoesNotHoldIt(t *testing.T) {
	s := New(Config{ConfigDir: t.TempDir(), OutputDir: t.TempDir(), CtlToken: "fixture-owner", ShellToken: "fixture-shell", RelayAgentToken: "fixture-relay"})
	defer s.Close()
	s.mu.Lock()
	s.pollGeneration++
	s.mu.Unlock()
	for path, token := range map[string]string{"/queue/idle": "fixture-shell", "/mcp-relay/poll/idle": "fixture-relay"} {
		r := httptest.NewRequest(http.MethodGet, path+"?timeout=30", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w, began := httptest.NewRecorder(), time.Now()
		s.Handler().ServeHTTP(w, r)
		if took := time.Since(began); w.Code != http.StatusOK || took > 5*time.Second {
			t.Errorf("%s: %d after %s", path, w.Code, took.Round(time.Second))
		}
	}
}
