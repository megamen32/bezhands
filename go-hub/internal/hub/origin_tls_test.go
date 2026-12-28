package hub

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOriginTLSEntry(t *testing.T) {
	client := originTLSFixture(t)
	t.Setenv("GPTADMIN_HTTPS_ENTRY", "1")
	d := t.TempDir()
	cfg := orderedConfig{MeshSocket: filepath.Join(d, "core.sock"), ObserverConfig: filepath.Join(d, "meshd.toml")}
	if err := os.WriteFile(cfg.ObserverConfig, []byte("[stream_services]\nother = 'preserved'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := registerMeshStreamService(cfg); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(cfg.ObserverConfig)
	if err != nil || !strings.Contains(string(data), "preserved") || !strings.Contains(string(data), "bezhands-https = '"+filepath.Join(d, "entry.sock")+"'") {
		t.Fatalf("registration: %s %v", data, err)
	}
	peer := strings.Repeat("a", 64)
	s := &Server{meshHubSocket: filepath.Join(d, "hub.sock"), ordered: &orderedControl{id: "hub", signedRoster: func() (verifiedRoster, error) {
		return verifiedRoster{Serial: 1, Issued: time.Now().Unix() - 1, Expires: time.Now().Unix() + 60, MaxStaleness: 60, members: map[string]bool{"hub": true}, nodes: map[string]rosterNode{peer: {ID: peer, Roles: []string{"leaf"}}}}, nil
	}}}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l, h := s.withOriginTLS(t.Context(), l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, r.RemoteAddr) }))
	srv := &http.Server{Handler: h}
	defer srv.Close()
	go srv.Serve(l)
	openClient := func(id string, probe bool, address string) net.Conn {
		c, err := net.Dial("unix", filepath.Join(d, "entry.sock"))
		if err != nil {
			t.Fatal(err)
		}
		c.SetDeadline(time.Now().Add(3 * time.Second))
		fmt.Fprintf(c, "{\"peer\":%q,\"service\":\"bezhands-https\",\"site\":\"example.com\",\"client\":%q,\"probe\":%t}\n", id, address, probe)
		return c
	}
	open := func(id string, probe bool) net.Conn { return openClient(id, probe, "192.0.2.10:1234") }
	s.mu.Lock()
	s.taskRuntimeClosed = true
	s.mu.Unlock()
	probe := open(peer, true)
	defer probe.Close()
	if reply, err := io.ReadAll(probe); err != nil || len(reply) != 0 {
		t.Fatalf("unready probe: %q %v", reply, err)
	}
	s.mu.Lock()
	s.taskRuntimeClosed = false
	s.mu.Unlock()
	good := open(peer, true)
	defer good.Close()
	if reply, err := io.ReadAll(good); err != nil || string(reply) != "OK\n" {
		t.Fatalf("ready probe: %q %v", reply, err)
	}
	s.mu.Lock()
	unlock := time.AfterFunc(300*time.Millisecond, s.mu.Unlock)
	busyProbe := open(peer, true)
	if reply, err := io.ReadAll(busyProbe); err != nil || string(reply) != "OK\n" {
		t.Fatalf("probe during brief lock contention: %q %v", reply, err)
	}
	busyProbe.Close()
	unlock.Stop()
	s.mu.Lock()
	unlock = time.AfterFunc(1600*time.Millisecond, s.mu.Unlock)
	stalledProbe := open(peer, true)
	if reply, err := io.ReadAll(stalledProbe); err != nil || len(reply) != 0 {
		t.Fatalf("probe during prolonged lock contention: %q %v", reply, err)
	}
	stalledProbe.Close()
	unlock.Stop()
	bad := open(strings.Repeat("b", 64), false)
	defer bad.Close()
	if err := tls.Client(bad, client).Handshake(); err == nil {
		t.Fatal("unknown peer admitted")
	}
	c := tls.Client(open(peer, false), client)
	defer c.Close()
	if _, err := io.WriteString(c, "GET / HTTP/1.1\r\nHost: example.com\r\nConnection: close\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	data, err = io.ReadAll(c)
	if err != nil || !strings.HasSuffix(string(data), "192.0.2.10:1234") {
		t.Fatalf("%s %v", data, err)
	}
	for _, address := range []string{"127.0.0.1:1234", "[::1]:1234", "[::ffff:127.0.0.1]:1234", "0.0.0.0:1234", ""} {
		invalid := openClient(peer, false, address)
		invalid.SetDeadline(time.Now().Add(500 * time.Millisecond))
		if reply, err := io.ReadAll(invalid); err != nil || len(reply) != 0 {
			t.Errorf("local client address %q was not closed: %q %v", address, reply, err)
		}
		invalid.Close()
	}
}

func TestOriginTLSSettingsFailClosed(t *testing.T) {
	base := map[string]string{"GPTADMIN_ORIGIN_TLS_HOSTS": "Home.example, two.example"}
	with := func(extra map[string]string) func(string) string {
		return func(key string) string {
			if value, ok := extra[key]; ok {
				return value
			}
			return base[key]
		}
	}
	files := map[string]string{"GPTADMIN_ORIGIN_TLS_CERT": "/c", "GPTADMIN_ORIGIN_TLS_KEY": "/k"}
	if config, err := originTLSFromEnv(with(files)); err != nil || config == nil || len(config.Hosts) != 2 || config.Hosts[0] != "home.example" {
		t.Fatalf("%+v %v", config, err)
	}
	if config, err := originTLSFromEnv(func(string) string { return "" }); config != nil || err != nil {
		t.Fatalf("off by default: %+v %v", config, err)
	}
	if config, err := originTLSFromEnv(with(map[string]string{"GPTADMIN_ORIGIN_TLS_ACME_TERMS": "accepted"})); err != nil || !config.ACMETermsAccepted {
		t.Fatalf("%+v %v", config, err)
	}
	for name, extra := range map[string]map[string]string{
		"no certificate and no accepted terms": {},
		"certificate without a key":            {"GPTADMIN_ORIGIN_TLS_CERT": "/c"},
	} {
		if config, err := originTLSFromEnv(with(extra)); err == nil || config != nil {
			t.Errorf("%s: %+v", name, config)
		}
	}
}

func TestOriginTLSServesOnlyItsNamesAndDropsForwardingClaims(t *testing.T) {
	handler := originTLSHandler([]string{"home.example"}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("CF-Connecting-IP") != "" {
			t.Error("trusted client IP claim")
		}
		if r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Forwarded-Host") != "" || r.Header.Get("X-Forwarded-Proto") != "https" {
			t.Errorf("client supplied forwarding headers: %v", r.Header)
		}
	}))
	for host, want := range map[string]int{"home.example": 200, "HOME.example:443": 200, "other.example": 421, "localhost": 421} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Host, r.TLS = host, &tls.ConnectionState{}
		r.Header.Set("X-Forwarded-For", "127.0.0.1")
		r.Header.Set("CF-Connecting-IP", "127.0.0.1")
		r.Header.Set("X-Forwarded-Host", "localhost")
		r.Header.Set("X-Forwarded-Proto", "http")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("%s: %d", host, w.Code)
		}
	}
}

func originTLSFixture(t *testing.T) *tls.Config {
	t.Helper()
	source := httptest.NewUnstartedServer(nil)
	source.StartTLS()
	defer source.Close()
	dir := t.TempDir()
	pair := source.TLS.Certificates[0]
	key, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	for name, block := range map[string]*pem.Block{"crt": {Type: "CERTIFICATE", Bytes: pair.Certificate[0]}, "key": {Type: "PRIVATE KEY", Bytes: key}} {
		if err := os.WriteFile(filepath.Join(dir, name), pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	roots := x509.NewCertPool()
	roots.AddCert(source.Certificate())
	t.Setenv("GPTADMIN_ORIGIN_TLS_HOSTS", "example.com")
	t.Setenv("GPTADMIN_ORIGIN_TLS_CERT", filepath.Join(dir, "crt"))
	t.Setenv("GPTADMIN_ORIGIN_TLS_KEY", filepath.Join(dir, "key"))
	return &tls.Config{RootCAs: roots, ServerName: "example.com"}
}

func originTLSClient(address string, config *tls.Config) *http.Client {
	return &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		TLSClientConfig: config, ForceAttemptHTTP2: true, DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, address)
		}}}
}

func readyOver(client *http.Client, url string) (string, error) {
	reply, err := client.Get(url)
	if err != nil {
		return "", err
	}
	defer reply.Body.Close()
	_, err = io.Copy(io.Discard, reply.Body)
	return reply.Proto + " " + reply.Status, err
}

// An update stops the old process before it starts the new one. The inherited
// socket keeps public TLS connections waiting in between, as it does for HTTP.
func TestOriginTLSWaitsForTheSuccessorOnTheInheritedSocket(t *testing.T) {
	config := originTLSFixture(t)
	first, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	inherited, err := first.(*net.TCPListener).File() // systemd's own descriptor
	if err != nil {
		t.Fatal(err)
	}
	defer inherited.Close()
	address := first.Addr().String()
	serve := func(listener net.Listener) func() {
		hub := New(Config{ConfigDir: t.TempDir(), OutputDir: t.TempDir(), CtlToken: "fixture-only"})
		ctx, stop := context.WithCancel(context.Background())
		stopped := make(chan error, 1)
		go func() { stopped <- hub.ServeContext(ctx, hub.EnableNodeHandoff(listener)) }()
		return func() {
			stop()
			if err := <-stopped; err != nil {
				t.Errorf("stop: %v", err)
			}
		}
	}
	secure, plain := originTLSClient(address, config), originTLSClient(address, nil)
	stopFirst := serve(first)
	if got, err := readyOver(secure, "https://example.com/livez"); got != "HTTP/2.0 200 OK" {
		t.Fatalf("TLS: %s %v", got, err)
	}
	if got, err := readyOver(plain, "http://"+address+"/livez"); got != "HTTP/1.1 200 OK" {
		t.Fatalf("plain HTTP: %s %v", got, err)
	}
	stopFirst()

	type result struct {
		got string
		err error
	}
	waiting := make(chan result, 1)
	go func() {
		got, err := readyOver(secure, "https://example.com/livez")
		waiting <- result{got, err}
	}()
	select {
	case early := <-waiting:
		t.Fatalf("not held during the replacement: %+v", early)
	case <-time.After(300 * time.Millisecond):
	}
	second, err := net.FileListener(inherited)
	if err != nil {
		t.Fatal(err)
	}
	defer serve(second)()
	if held := <-waiting; held.got != "HTTP/2.0 200 OK" {
		t.Fatalf("the held connection was lost: %+v", held)
	}
}

func TestTLSOrPlainListenerDeliversAcceptedConnectionsAfterClose(t *testing.T) {
	base, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listener := newTLSOrPlainListener(base, &tls.Config{})
	dial := func() net.Conn {
		conn, err := net.Dial("tcp", base.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		return conn
	}
	waiting := func() int {
		listener.mu.Lock()
		defer listener.mu.Unlock()
		return len(listener.waiting)
	}
	silent, speaking := dial(), dial()
	for deadline := time.Now().Add(5 * time.Second); waiting() != 2; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("connections were not accepted")
		}
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := speaking.Write([]byte("GET")); err != nil {
		t.Fatal(err)
	}
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 3)
	if _, err := io.ReadFull(conn, got); err != nil || string(got) != "GET" {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := listener.Accept(); err == nil {
		t.Fatal("a closed listener still accepts")
	}
	if _, err := silent.Read(got); err != io.EOF {
		t.Fatalf("silent connection: %v", err)
	}
}
