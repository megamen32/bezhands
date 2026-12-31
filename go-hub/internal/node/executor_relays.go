package node

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"
)

type executorRelayRoute struct {
	ServerName string         `json:"server_name"`
	Executor   netip.AddrPort `json:"executor"`
}

type executorRelayConfig struct {
	Listen        netip.AddrPort       `json:"listen"`
	Routes        []executorRelayRoute `json:"routes"`
	MaxStreams    int                  `json:"max_streams"`
	StreamTimeout string               `json:"stream_timeout"`
}

type executorRelaySettings struct {
	listen  netip.AddrPort
	routes  map[string]netip.AddrPort
	streams int
	timeout time.Duration
}

var errExecutorRelays = errors.New("BEZHANDS_EXECUTOR_RELAYS requires one listen IP:port, distinct server_name to executor IP:port routes, max_streams (1..128) and stream_timeout (0..5m]")

func parseExecutorRelays(raw string) (executorRelaySettings, error) {
	var cfg executorRelayConfig
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil || dec.Decode(new(any)) != io.EOF {
		return executorRelaySettings{}, errExecutorRelays
	}
	listen := cfg.Listen
	timeout, err := time.ParseDuration(cfg.StreamTimeout)
	if err != nil || timeout <= 0 || timeout > 5*time.Minute ||
		cfg.MaxStreams < 1 || cfg.MaxStreams > 128 || len(cfg.Routes) == 0 || len(cfg.Routes) > 128 ||
		!listen.IsValid() || listen.Port() == 0 || listen.Addr().Zone() != "" || listen.Addr().IsMulticast() {
		return executorRelaySettings{}, errExecutorRelays
	}
	routes := make(map[string]netip.AddrPort, len(cfg.Routes))
	for _, route := range cfg.Routes {
		address := route.Executor.Addr()
		name := strings.ToLower(route.ServerName)
		if !validExecutorRelayName(name) || routes[name].IsValid() ||
			!address.IsValid() || route.Executor.Port() == 0 || address.Zone() != "" ||
			address.IsMulticast() || address.IsUnspecified() ||
			listen.Port() == route.Executor.Port() &&
				(listen.Addr().Unmap() == address.Unmap() || listen.Addr().IsUnspecified()) {
			return executorRelaySettings{}, errExecutorRelays
		}
		routes[name] = route.Executor
	}
	return executorRelaySettings{listen, routes, cfg.MaxStreams, timeout}, nil
}

func validExecutorRelayName(name string) bool {
	if len(name) > 253 || !strings.Contains(name, ".") || net.ParseIP(name) != nil {
		return false
	}
	for label := range strings.SplitSeq(name, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

// StartExecutorRelays dispatches a TLS stream by its public SNI to a fixed
// target. It has no mesh, TLS keys, writer checks or HTTP dispatch.
func StartExecutorRelays(parent context.Context, raw string) (func(), error) {
	if raw == "" {
		return func() {}, nil
	}
	cfg, err := parseExecutorRelays(raw)
	if err != nil {
		return nil, err
	}
	listener, err := net.ListenTCP("tcp", net.TCPAddrFromAddrPort(cfg.listen))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	shut := sync.OnceFunc(func() {
		cancel()
		listener.Close()
	})
	fence := context.AfterFunc(ctx, shut)
	slots := make(chan struct{}, cfg.streams)
	var running sync.WaitGroup
	running.Go(func() {
		for {
			client, err := listener.AcceptTCP()
			if err != nil {
				shut()
				return
			}
			select {
			case slots <- struct{}{}:
				running.Go(func() {
					defer func() { <-slots }()
					relayExecutorStream(ctx, client, cfg)
				})
			default:
				client.Close()
			}
		}
	})
	return func() {
		fence()
		shut()
		running.Wait()
	}, nil
}

// The TLS parser may read beyond the ClientHello. Save every byte it reads so
// the executor receives the original transcript. Do not send parser alerts
// back to the client: only the executor may speak TLS to it.
type relayHelloConn struct {
	net.Conn
	input io.Reader
}

func (c relayHelloConn) Read(p []byte) (int, error) { return c.input.Read(p) }
func (relayHelloConn) Write(p []byte) (int, error)  { return len(p), nil }

const maxRelayHelloBytes = 64 << 10 // Security ceiling for untrusted pre-routing input.

var errRelayHelloCaptured = errors.New("executor relay captured ClientHello")

func readRelayHello(ctx context.Context, client net.Conn) (string, []byte, error) {
	var seen bytes.Buffer
	peek := relayHelloConn{client, io.TeeReader(io.LimitReader(client, maxRelayHelloBytes), &seen)}
	var name string
	parser := tls.Server(peek, &tls.Config{
		MinVersion: tls.VersionTLS13,
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			name = strings.ToLower(hello.ServerName)
			return nil, errRelayHelloCaptured
		},
	})
	if err := parser.HandshakeContext(ctx); !errors.Is(err, errRelayHelloCaptured) {
		return "", nil, err
	}
	return name, seen.Bytes(), nil
}

func relayExecutorStream(parent context.Context, client *net.TCPConn, cfg executorRelaySettings) {
	defer client.Close()
	ctx, cancel := context.WithTimeout(parent, cfg.timeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	client.SetDeadline(deadline)
	in := context.AfterFunc(ctx, func() { client.Close() })
	defer in()
	name, hello, err := readRelayHello(ctx, client)
	target := cfg.routes[name]
	if err != nil || !target.IsValid() {
		return
	}
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", target.String())
	if err != nil {
		return
	}
	executor := conn.(*net.TCPConn)
	defer executor.Close()
	out := context.AfterFunc(ctx, func() { executor.Close() })
	defer out()
	executor.SetDeadline(deadline)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(executor, io.MultiReader(bytes.NewReader(hello), client))
		_ = executor.CloseWrite()
	}()
	_, _ = io.Copy(client, executor)
	_ = client.CloseWrite()
	<-done
}
