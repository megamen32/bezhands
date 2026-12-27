package hub

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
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
	s := New(Config{Addr: listener.Addr().String(), ConfigDir: t.TempDir(), OutputDir: t.TempDir(), CtlToken: "fixture-owner", ShutdownGrace: grace})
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

func TestPlannedStopNamesTheTaskThatGoesOn(t *testing.T) {
	node := startStoppingNode(t, 3*time.Second, func() {})
	identity := map[string]string{"server_id": "local-id", "public_key": "local-key", "fingerprint": "local-fingerprint"}
	if err := node.RegisterLocalExecutor("local", identity, strings.Repeat("t", 32)); err != nil {
		t.Fatal(err)
	}
	result := make(chan map[string]any, 1)
	go func() {
		var answer map[string]any
		r, _ := http.NewRequest(http.MethodPost, node.url+"/mcp-relay/call", strings.NewReader(`{"target":"shell:local","tool":"shell_exec","arguments":{"cmd":"sleep 60"},"background":false,"timeout":30}`))
		r.Header.Set("Authorization", "Bearer fixture-owner")
		if response, err := http.DefaultClient.Do(r); err == nil {
			_ = json.NewDecoder(response.Body).Decode(&answer)
			response.Body.Close()
		}
		result <- answer
	}()
	time.Sleep(200 * time.Millisecond)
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
