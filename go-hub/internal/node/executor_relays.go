package node

import (
	"context"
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
	Listen   netip.AddrPort `json:"listen"`
	Executor netip.AddrPort `json:"executor"`
}

type executorRelayConfig struct {
	Routes        []executorRelayRoute `json:"routes"`
	MaxStreams    int                  `json:"max_streams"`
	StreamTimeout string               `json:"stream_timeout"`
}

var errExecutorRelays = errors.New("BEZHANDS_EXECUTOR_RELAYS requires distinct fixed IP:port routes, max_streams (1..128) and stream_timeout (0..5m]")

func parseExecutorRelays(raw string) (executorRelayConfig, time.Duration, error) {
	var cfg executorRelayConfig
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil || dec.Decode(new(any)) != io.EOF {
		return cfg, 0, errExecutorRelays
	}
	timeout, err := time.ParseDuration(cfg.StreamTimeout)
	if err != nil || timeout <= 0 || timeout > 5*time.Minute ||
		cfg.MaxStreams < 1 || cfg.MaxStreams > 128 || len(cfg.Routes) == 0 || len(cfg.Routes) > 128 {
		return cfg, 0, errExecutorRelays
	}
	listeners := make(map[netip.AddrPort]bool, len(cfg.Routes))
	for _, route := range cfg.Routes {
		address := route.Executor.Addr()
		if !route.Listen.IsValid() || route.Listen.Port() == 0 || route.Listen.Addr().Zone() != "" ||
			!address.IsValid() || route.Executor.Port() == 0 || address.Zone() != "" ||
			address.IsMulticast() || address.IsUnspecified() || listeners[route.Listen] {
			return cfg, 0, errExecutorRelays
		}
		listeners[route.Listen] = true
	}
	for _, route := range cfg.Routes {
		for listen := range listeners {
			if listen.Port() == route.Executor.Port() &&
				(listen.Addr().Unmap() == route.Executor.Addr().Unmap() || listen.Addr().IsUnspecified()) {
				return cfg, 0, errExecutorRelays
			}
		}
	}
	return cfg, timeout, nil
}

// StartExecutorRelays forwards a finite set of explicitly configured TCP
// streams unchanged. It has no mesh, TLS keys, writer checks or HTTP dispatch.
func StartExecutorRelays(parent context.Context, raw string) (func(), error) {
	if raw == "" {
		return func() {}, nil
	}
	cfg, timeout, err := parseExecutorRelays(raw)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	var listeners []*net.TCPListener
	shut := sync.OnceFunc(func() {
		cancel()
		for _, listener := range listeners {
			listener.Close()
		}
	})
	for _, route := range cfg.Routes {
		listener, err := net.ListenTCP("tcp", net.TCPAddrFromAddrPort(route.Listen))
		if err != nil {
			shut()
			return nil, err
		}
		listeners = append(listeners, listener)
	}
	fence := context.AfterFunc(ctx, shut)
	slots := make(chan struct{}, cfg.MaxStreams)
	var running sync.WaitGroup
	for i, route := range cfg.Routes {
		listener := listeners[i]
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
						relayExecutorStream(ctx, client, route.Executor, timeout)
					})
				default:
					client.Close()
				}
			}
		})
	}
	return func() {
		fence()
		shut()
		running.Wait()
	}, nil
}

func relayExecutorStream(parent context.Context, client *net.TCPConn, target netip.AddrPort, timeout time.Duration) {
	defer client.Close()
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	backend, err := (&net.Dialer{}).DialContext(ctx, "tcp", target.String())
	if err != nil {
		return
	}
	executor := backend.(*net.TCPConn)
	defer executor.Close()
	stop := context.AfterFunc(ctx, func() {
		client.Close()
		executor.Close()
	})
	defer stop()
	var copyBack sync.WaitGroup
	copyBack.Go(func() {
		if _, err := io.Copy(client, executor); err != nil {
			cancel()
		}
		client.CloseWrite()
	})
	if _, err := io.Copy(executor, client); err != nil {
		cancel()
	}
	executor.CloseWrite()
	copyBack.Wait()
}
