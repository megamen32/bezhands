package hub

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/megamen32/gptadmin/go-hub/internal/hub/controlstore"
	"github.com/megamen32/gptadmin/go-hub/internal/hub/floating"
	"github.com/megamen32/gptadmin/go-shellmcp/remotemcp"
	meshcore "github.com/megamen32/mesh-core/bindings/go"
)

// floatingNet is a network of voting Hubs. Everything between them is real but
// the mesh daemon: it only says who leads and carries the requests.
type floatingNet struct {
	t   *testing.T
	ids []string

	mu     sync.Mutex
	nodes  map[string]*floatingNode
	leader map[string]string // by the node that looks
	cut    map[string]bool   // nobody reaches it and it reaches nobody
	blind  map[string]bool   // it cannot reach the MCP server
	ahead  atomic.Int64      // how far the clock of every Hub is moved on

	voteless atomic.Bool            // claims get lost on the way
	hello    atomic.Pointer[func()] // runs once, before a Hub answers whether it is there
}

type floatingNode struct {
	*Server
	dir, secret, previous string
	socket                string
	stop                  context.CancelFunc
}

func newFloatingNet(t *testing.T, ids ...string) *floatingNet {
	n := &floatingNet{t: t, ids: ids, nodes: map[string]*floatingNode{}, leader: map[string]string{}, cut: map[string]bool{}, blind: map[string]bool{}}
	for _, id := range ids {
		n.leader[id] = ids[0]
		n.start(id, t.TempDir(), "shared-secret", "")
	}
	t.Cleanup(func() {
		for _, node := range n.nodes {
			node.stop()
			_ = node.Close()
		}
	})
	return n
}

func (n *floatingNet) start(id, dir, secret, previous string) {
	n.t.Helper()
	sockets := shortSocketDir(n.t)
	node := &floatingNode{dir: dir, secret: secret, previous: previous, socket: filepath.Join(sockets, "hub.sock")}
	daemon, err := net.Listen("unix", filepath.Join(sockets, "mesh.sock"))
	if err != nil {
		n.t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { n.serveMesh(id, w, r) })}
	go func() { _ = server.Serve(daemon) }()
	n.t.Cleanup(func() { _ = server.Close() })
	client, err := meshcore.New(daemon.Addr().String())
	if err != nil {
		n.t.Fatal(err)
	}
	store, err := controlstore.OpenOrderedLwwStore(filepath.Join(dir, "ordered-control.json"), id)
	if err != nil {
		n.t.Fatal(err)
	}
	n.t.Setenv("GPTADMIN_AUTH_MODE", "")
	n.t.Setenv("GPTADMIN_CONFIG_DIR", dir)
	cfg := FromEnv()
	cfg.CtlToken, cfg.OAuthClientSecret, cfg.PreviousSecret = "fixture-owner", secret, previous
	cfg.Now = func() time.Time { return time.Now().Add(time.Duration(n.ahead.Load())) }
	node.Server = New(cfg)
	node.ordered = &orderedControl{OrderedLwwStore: store, id: id, statusFile: filepath.Join(dir, "owner-status.json"), mesh: client}
	ctx, stop := context.WithCancel(context.Background())
	node.stop = stop
	node.startFloating(ctx)
	node.floating.pool = remotemcp.New(func(ctx context.Context, network, address string) (net.Conn, error) {
		if n.is(n.blind, id) {
			return nil, errors.New("no route from " + id)
		}
		return (&net.Dialer{}).DialContext(ctx, network, address)
	})
	node.serveOrderedMesh(ctx, node.socket)
	n.mu.Lock()
	n.nodes[id] = node
	n.mu.Unlock()
	n.elect(id, n.leader[id])
}

func (n *floatingNet) is(set map[string]bool, id string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return set[id]
}

func (n *floatingNet) set(set map[string]bool, id string, on bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	set[id] = on
}

// elect changes who leads in the eyes of one node, or of all when by is empty.
func (n *floatingNet) elect(by, leader string) {
	n.t.Helper()
	for _, id := range n.ids {
		if by != "" && by != id || n.nodes[id] == nil {
			continue
		}
		n.mu.Lock()
		n.leader[id] = leader
		path := filepath.Join(n.nodes[id].dir, "owner-status.json")
		n.mu.Unlock()
		if err := os.WriteFile(path, orderedJSON(map[string]any{"roles": map[string]any{"coordinator": map[string]any{"owner_node_id": leader}}}), 0o600); err != nil {
			n.t.Fatal(err)
		}
	}
}

// crash ends a node without giving it time to store anything.
func (n *floatingNet) crash(id string) {
	n.set(n.cut, id, true)
	n.nodes[id].stop()
}

func (n *floatingNet) restart(id string, orderly bool) {
	node := n.nodes[id]
	if orderly {
		_ = node.Close()
	}
	n.crash(id)
	n.start(id, node.dir, node.secret, node.previous)
	n.set(n.cut, id, false)
}

func (n *floatingNet) serveMesh(from string, w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/v1/status" {
		n.mu.Lock()
		defer n.mu.Unlock()
		alive, nodes := map[string]any{}, []map[string]any{}
		for _, id := range n.ids {
			alive[id] = map[string]any{"status": "alive"}
			nodes = append(nodes, map[string]any{"node_id": id, "roles": []string{"candidate"}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"owners": map[string]any{"coordinator": map[string]any{"owner_node_id": n.leader[from]}}, "alive_table": alive,
			"roster": map[string]any{"domain_id": "qa", "nodes": nodes, "format": "mesh-roster/2", "serial": 1, "issued_at": 1, "expires_at": 4102444800, "max_staleness": 4102444799}})
		return
	}
	var request struct {
		Peer string          `json:"peer"`
		Body json.RawMessage `json:"body"`
	}
	_ = json.NewDecoder(r.Body).Decode(&request)
	if strings.Contains(string(request.Body), `"hello"`) {
		if meanwhile := n.hello.Swap(nil); meanwhile != nil {
			(*meanwhile)()
		}
	}
	n.mu.Lock()
	peer, cut := n.nodes[request.Peer], n.cut[from] || n.cut[request.Peer]
	n.mu.Unlock()
	if cut || peer == nil || n.voteless.Load() && strings.Contains(string(request.Body), `"claim"`) {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	conn, err := net.Dial("unix", peer.socket)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer conn.Close()
	_, _ = conn.Write(orderedJSON(map[string]any{"peer": from, "body": request.Body}))
	_ = conn.(*net.UnixConn).CloseWrite()
	reply, _ := io.ReadAll(conn)
	if len(reply) == 0 || n.is(n.cut, from) || n.is(n.cut, request.Peer) {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	_, _ = w.Write(reply)
}

// record puts one server into every Hub, as the record exchange would.
func (n *floatingNet) record(r floating.Record) {
	n.t.Helper()
	for _, node := range n.nodes {
		if _, err := node.ordered.Put(context.Background(), floatingDomain, r.Name, orderedJSON(r), 0); err != nil {
			n.t.Fatal(err)
		}
		node.loadFloating()
	}
}

// call is one client request to one Hub.
func (n *floatingNet) call(id, key string, extra ...map[string]any) map[string]any {
	n.t.Helper()
	body := map[string]any{"target": "mcp:net:counter", "tool": "add", "arguments": map[string]any{"by": 1}, "timeout": 5}
	if key != "" {
		body["idempotency_key"] = key
	}
	for _, more := range extra {
		for k, v := range more {
			body[k] = v
		}
	}
	reply := n.post(id, "/mcp-relay/call", body)
	if failureCode(reply) == "instructions_required" {
		body["context"] = reply["context"]
		reply = n.post(id, "/mcp-relay/call", body)
	}
	return reply
}

func (n *floatingNet) post(id, path string, body any) map[string]any {
	n.t.Helper()
	r := httptest.NewRequest(http.MethodPost, "http://hub.example"+path, strings.NewReader(string(orderedJSON(body))))
	r.Header.Set("Authorization", "Bearer fixture-owner")
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	n.nodes[id].Handler().ServeHTTP(w, r)
	var reply map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		n.t.Fatalf("HTTP %d: %s", w.Code, w.Body.String())
	}
	return reply
}

func failureCode(reply map[string]any) string { return firstString(mapValue(reply["error"]), "code") }

// counter is an MCP server that counts what it really executed.
type counter struct {
	*httptest.Server
	runs   atomic.Int64
	token  atomic.Value
	answer atomic.Pointer[chan struct{}] // when set, answers wait for it
}

func newCounter(t *testing.T) *counter {
	c := &counter{}
	c.token.Store("")
	c.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token := c.token.Load().(string); token != "" && r.Header.Get("Authorization") != "Bearer "+token {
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
		var result map[string]any
		switch request.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{}, "serverInfo": map[string]any{"name": "counter", "version": "1"}}
		case "tools/list":
			schema := map[string]any{"type": "object"}
			result = map[string]any{"tools": []any{map[string]any{"name": "add", "inputSchema": schema},
				map[string]any{"name": "read", "inputSchema": schema, "annotations": map[string]any{"readOnlyHint": true}}}}
		case "tools/call":
			total := c.runs.Load()
			if request.Params.Name == "add" {
				total = c.runs.Add(1)
			}
			if wait := c.answer.Load(); wait != nil {
				select {
				case <-*wait:
				case <-r.Context().Done():
					return
				}
			}
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "ok"}}, "structuredContent": map[string]any{"total": total}}
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
			return
		default:
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
	}))
	t.Cleanup(c.Close)
	return c
}

func (c *counter) hold() (release func()) {
	wait := make(chan struct{})
	c.answer.Store(&wait)
	return sync.OnceFunc(func() { c.answer.Store(nil); close(wait) })
}

func total(reply map[string]any) int {
	return intFromAny(mapValue(mapValue(reply["response"])["structuredContent"])["total"])
}

func eventually(t *testing.T, what string, ready func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if ready() {
			return
		}
	}
	t.Fatal("never happened: " + what)
}
