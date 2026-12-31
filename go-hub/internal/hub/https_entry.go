package hub

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/pelletier/go-toml/v2"
)

const entryService = "bezhands-https"

// entryReady reports whether this Hub can end TLS for the public name itself.
// Then it takes HTTPS from entries through meshd without a switch of its own.
func entryReady() bool {
	origin, err := originTLSFromEnv(os.Getenv)
	return err == nil && origin != nil
}

func entryPath(hub string) string { return filepath.Join(filepath.Dir(hub), "entry.sock") }

func registerEntry(raw []byte, path string) ([]byte, error) {
	var cfg map[string]any
	if err := toml.Unmarshal(raw, &cfg); err != nil {
		return nil, err
	}
	services, ok := cfg["stream_services"].(map[string]any)
	if !ok {
		return nil, errors.New("invalid stream services")
	}
	if services[entryService] == path {
		return raw, nil
	}
	services[entryService] = path
	return toml.Marshal(cfg)
}

type entryConn struct {
	net.Conn
	reader *bufio.Reader
	addr   net.Addr
}

func (c *entryConn) Read(p []byte) (int, error) { return c.reader.Read(p) }
func (c *entryConn) RemoteAddr() net.Addr       { return c.addr }

func (s *Server) listenEntry(ctx context.Context, l *tlsOrPlainListener, sites []string) error {
	path := entryPath(s.meshHubSocket)
	removeStaleObserverSocket(path)
	local, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	if err = os.Chmod(path, 0600); err != nil {
		local.Close()
		return err
	}
	go func() {
		select {
		case <-ctx.Done():
		case <-l.done:
		}
		local.Close()
	}()
	go func() {
		for {
			c, err := local.Accept()
			if err != nil {
				return
			}
			go s.receiveEntry(ctx, l, sites, c)
		}
	}()
	return nil
}

func (s *Server) receiveEntry(ctx context.Context, l *tlsOrPlainListener, sites []string, c net.Conn) {
	handed := false
	defer func() {
		if !handed {
			c.Close()
		}
	}()
	c.SetDeadline(time.Now().Add(2 * time.Second))
	reader := bufio.NewReaderSize(c, 1024)
	line, err := reader.ReadSlice('\n')
	var h struct {
		Peer, Service, Site, Client string
		Probe                       bool
	}
	if err != nil || json.Unmarshal(line, &h) != nil || h.Service != entryService || !slices.Contains(sites, h.Site) {
		return
	}
	r, err := s.ordered.signedRoster()
	if err != nil || !entryAdmits(r, s.ordered.id, h.Peer, time.Now().Unix()) {
		return
	}
	if h.Probe && r.nodes[s.ordered.id].standby() {
		_, records := s.connectionRights.current()
		if standbyReady(records, s.now()) {
			if _, err := l.config.GetCertificate(&tls.ClientHelloInfo{ServerName: h.Site}); err == nil {
				c.Write([]byte("OK\n"))
			}
		}
		return
	}
	if h.Probe {
		check, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		defer cancel()
		// Independent commands can use a synchronized reader during an election.
		if s.stateLocks.stalled(time.Now()) {
			return
		}
		locked := s.mu.TryLock()
		for !locked {
			timer := time.NewTimer(5 * time.Millisecond)
			select {
			case <-check.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			locked = s.mu.TryLock()
		}
		ready := s.ingressReadyLocked() && !s.rightsUnconfirmed.Load()
		s.mu.Unlock()
		if ready {
			if _, err := l.config.GetCertificate(&tls.ClientHelloInfo{ServerName: h.Site}); err == nil && check.Err() == nil {
				c.Write([]byte("OK\n"))
			}
		}
		return
	}
	addr, err := netip.ParseAddrPort(h.Client)
	if err != nil || addr.Addr().Unmap().IsLoopback() || addr.Addr().IsUnspecified() {
		return
	}
	c.SetDeadline(time.Time{})
	// Preserve any ClientHello bytes read together with the preface. Never sniff plaintext here.
	stream := tls.Server(&entryConn{c, reader, net.TCPAddrFromAddrPort(addr)}, l.config)
	select {
	case l.ready <- stream:
		handed = true
	case <-ctx.Done():
	case <-l.done:
	}
}
