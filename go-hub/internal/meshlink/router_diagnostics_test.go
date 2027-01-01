package meshlink

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Exercise the same HTTP bytes as a mesh stream, with an in-memory pipe
// so the observable failure cases do not depend on host socket support.
func TestUnansweredMeshRequestsLeaveOneSanitizedDiagnosticEach(t *testing.T) {
	var logs bytes.Buffer
	oldWriter := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(oldWriter)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var executed, sent, opens atomic.Int64
	var refuse atomic.Bool
	router := NewRouter("synthetic")
	router.dialStream = func(_ context.Context, _, peer string, _ time.Duration) (net.Conn, error) {
		opens.Add(1)
		if peer != peerB {
			t.Errorf("unexpected peer %q", peer)
		}
		if refuse.Load() {
			return nil, ErrNotOpened
		}
		client, owner := net.Pipe()
		go func() {
			defer owner.Close()
			req, err := http.ReadRequest(bufio.NewReader(owner))
			if err != nil {
				return
			}
			defer req.Body.Close()
			_, _ = io.Copy(io.Discard, req.Body)
			executed.Add(1)
			switch req.URL.Path {
			case "/abort":
				return
			case "/cancel":
				cancel()
				_, _ = io.Copy(io.Discard, owner)
			default:
				_, _ = io.WriteString(owner, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok")
			}
		}()
		return client, nil
	}
	call := func(ctx context.Context, path string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://mesh-peer.invalid"+path+"?private=synthetic-private-url", strings.NewReader("synthetic-private-body"))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer synthetic-private-token")
		return router.Do(req, peerB, 3*time.Second, func() { sent.Add(1) })
	}
	response, err := call(t.Context(), "/ok")
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if _, err := call(t.Context(), "/abort"); err == nil || errors.Is(err, ErrNotOpened) {
		t.Fatalf("aborted response outcome: %v", err)
	}
	if _, err := call(ctx, "/cancel"); err == nil || errors.Is(err, ErrNotOpened) {
		t.Fatalf("cancelled response outcome: %v", err)
	}
	refuse.Store(true)
	if _, err := call(t.Context(), "/refused"); !errors.Is(err, ErrNotOpened) {
		t.Fatalf("refused route outcome: %v", err)
	}
	if stats := router.Stats()[peerB]; stats.Delivered != 1 || stats.Unanswered != 2 || stats.Fallback != 1 {
		t.Fatalf("stats=%+v", stats)
	}
	if executed.Load() != 3 || sent.Load() != 3 || opens.Load() != 4 {
		t.Fatalf("executed=%d sent=%d opens=%d", executed.Load(), sent.Load(), opens.Load())
	}
	log.SetOutput(oldWriter)
	output := logs.String()
	for _, expected := range []string{
		"mesh_command_unanswered peer=" + peerB + " ordinal=1 cause=eof",
		"mesh_command_unanswered peer=" + peerB + " ordinal=2 cause=cancelled",
	} {
		if !strings.Contains(output, expected) {
			t.Fatalf("missing diagnostic %q; got %q", expected, output)
		}
	}
	if strings.Count(output, "mesh_command_unanswered ") != 2 || strings.Contains(output, "synthetic-private-") {
		t.Fatalf("incorrect diagnostic count or private data in log: %q", output)
	}
}

func TestUnansweredCauseReportsOnlyObservedClass(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{context.Canceled, "cancelled"},
		{context.DeadlineExceeded, "deadline"},
		{io.EOF, "eof"},
		{io.ErrUnexpectedEOF, "eof"},
		{&net.DNSError{Err: "sensitive-host", IsTimeout: true}, "timeout"},
		{errors.New("private error text"), "transport_error"},
	} {
		if got := unansweredCause(tc.err); got != tc.want {
			t.Errorf("cause=%q, want %q", got, tc.want)
		}
	}
}
