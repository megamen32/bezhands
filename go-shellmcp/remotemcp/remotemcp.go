// Package remotemcp calls MCP servers over HTTP that belong to no machine.
// A Hub uses it for floating MCP servers, so it keeps no registry: every call
// brings the whole definition, and sessions live only in memory.
package remotemcp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptrace"
	"sync"
	"sync/atomic"
	"time"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/mcpclient"
	"github.com/megamen32/gptadmin/go-shellmcp/internal/supervisor"
)

const (
	maxSessions = 64
	sessionIdle = 5 * time.Minute
)

// Server is one definition. Calls with different scopes share no session.
type Server struct {
	Name, URL string
	Headers   map[string]string
	Scope     string
}

// State says what is known about a call that may have an effect.
type State string

const (
	NotSent  State = "not_sent" // the server never got the call: another node may try
	Answered State = "answered" // the server answered, with a result or an error
	Unknown  State = "unknown"  // the call left, no answer came: never repeat it
)

type Outcome struct {
	Result map[string]any
	State  State
	Err    error
}

type session struct {
	client *mcpclient.Client
	active int
	used   time.Time
}

type Pool struct {
	mu       sync.Mutex
	sessions map[[sha256.Size]byte]*session
	http     *http.Client
}

// New makes a pool. dial replaces the ordinary network when it is not nil.
func New(dial func(ctx context.Context, network, address string) (net.Conn, error)) *Pool {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if dial != nil {
		transport.DialContext = dial
	}
	return &Pool{sessions: map[[sha256.Size]byte]*session{}, http: &http.Client{Timeout: 30 * time.Second, Transport: watched{transport}}}
}

func (p *Pool) Close() {
	p.mu.Lock()
	sessions := p.sessions
	p.sessions = map[[sha256.Size]byte]*session{}
	p.mu.Unlock()
	for _, s := range sessions {
		s.client.CloseAll()
	}
	p.http.CloseIdleConnections()
}

func (p *Pool) Tools(ctx context.Context, server Server) ([]map[string]any, error) {
	client, release := p.acquire(server)
	defer release()
	return client.ListTools(ctx, server.agent())
}

func (p *Pool) Call(ctx context.Context, server Server, tool string, arguments, meta map[string]any) Outcome {
	client, release := p.acquire(server)
	defer release()
	var left atomic.Bool
	result, err := client.CallToolScopedWithMeta(context.WithValue(ctx, leftKey{}, &left), server.agent(), tool, arguments, meta, "")
	return Outcome{Result: result, State: stateOf(left.Load(), err), Err: err}
}

func stateOf(left bool, err error) State {
	switch {
	case err == nil, left && mcpclient.ServerRefused(err):
		return Answered
	case left:
		return Unknown
	}
	return NotSent
}

// AuthorizationRequired: the server wants other credentials.
func AuthorizationRequired(err error) bool { return mcpclient.IsAuthorizationRequired(err) }

func (s Server) agent() supervisor.Agent {
	// AdminAttached takes header values literally and follows no redirect.
	return supervisor.Agent{Ref: s.Name, Name: s.Name, Enabled: true, Transport: "streamable-http", URL: s.URL, Headers: s.Headers, AdminAttached: true}
}

func (s Server) key() [sha256.Size]byte {
	raw, _ := json.Marshal(s)
	return sha256.Sum256(raw)
}

func (p *Pool) acquire(server Server) (*mcpclient.Client, func()) {
	key, now := server.key(), time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	current := p.sessions[key]
	if current == nil {
		client := mcpclient.New()
		client.HTTP = p.http
		current = &session{client: client}
		p.sessions[key] = current
	}
	current.active++
	current.used = now
	p.evictLocked(now)
	return current.client, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		current.active--
		current.used = time.Now()
	}
}

// evictLocked drops idle sessions, and the longest unused ones over the limit.
func (p *Pool) evictLocked(now time.Time) {
	for {
		var oldest *session
		var at [sha256.Size]byte
		for key, s := range p.sessions {
			if s.active == 0 && (oldest == nil || s.used.Before(oldest.used)) {
				oldest, at = s, key
			}
		}
		if oldest == nil || len(p.sessions) <= maxSessions && now.Sub(oldest.used) < sessionIdle {
			return
		}
		delete(p.sessions, at)
		go oldest.client.CloseAll()
	}
}

type leftKey struct{}

// watched notes whether a tools/call request got a connection. Go repeats a
// POST on its own only while nothing of it was written, so the last attempt
// decides.
type watched struct{ next http.RoundTripper }

func (w watched) CloseIdleConnections() {
	if closer, ok := w.next.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

func (w watched) RoundTrip(r *http.Request) (*http.Response, error) {
	left, _ := r.Context().Value(leftKey{}).(*atomic.Bool)
	if left == nil || !isToolCall(r) {
		return w.next.RoundTrip(r)
	}
	trace := &httptrace.ClientTrace{
		GetConn: func(string) { left.Store(false) },
		GotConn: func(httptrace.GotConnInfo) { left.Store(true) },
	}
	return w.next.RoundTrip(r.WithContext(httptrace.WithClientTrace(r.Context(), trace)))
}

func isToolCall(r *http.Request) bool {
	if r.GetBody == nil {
		return true
	}
	body, err := r.GetBody()
	if err != nil {
		return true
	}
	defer body.Close()
	var request struct {
		Method string `json:"method"`
	}
	return json.NewDecoder(body).Decode(&request) != nil || request.Method == "tools/call"
}
