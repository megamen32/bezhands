package main_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestTLSPublisher(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("fixture uses Linux localhost resolution and process signals")
	}
	const host = "tls-demo.localhost"
	const secret = "sentinel-readable-only-at-the-terminator"
	cli := bin(t)
	bind, https, plain := freePort(t), freePort(t), freePort(t)
	proxy := recordRelay(t, https)
	origin := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, r.URL.Path)
	}))
	cert, pool := publisherCertificate(t, host)
	origin.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	origin.StartTLS()
	defer origin.Close()

	startFRPS := func(bind, https, plain int) *proc {
		t.Helper()
		cfg := filepath.Join(t.TempDir(), "frps.toml")
		text := fmt.Sprintf(`bindAddr = "127.0.0.1"
bindPort = %d
vhostHTTPSPort = %d
vhostHTTPPort = %d
subDomainHost = "localhost"
auth.token = "local-fixture"
`, bind, https, plain)
		if err := os.WriteFile(cfg, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		server := launch(t, filepath.Join(buildDir, "frps"), []string{"-c", cfg}, os.Environ())
		if !server.waitLine(t, "frps started", onlineWait) {
			t.Fatal(server.out.String())
		}
		return server
	}
	server := startFRPS(bind, https, plain)
	publicURL := "https://" + host + ":" + proxy.port
	ready := fmt.Sprintf(`{"url":%q,"ready":true}`, publicURL)
	home := t.TempDir()
	start := func(bind, port int, sub string) *proc {
		t.Helper()
		args := []string{"tls", "--config", filepath.Join(t.TempDir(), "absent.toml"),
			"--sub", sub, "--domain", "localhost", "--endpoints", fmt.Sprintf("127.0.0.1:%d", bind),
			"--token", "local-fixture", "--public-port", proxy.port, strconv.Itoa(port)}
		var env []string
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "BEZHOOK_") && !strings.HasPrefix(kv, "HOME=") {
				env = append(env, kv)
			}
		}
		return launch(t, cli, args, append(env, "HOME="+home))
	}
	local := origin.Listener.Addr().(*net.TCPAddr).Port
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}, DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
	fetch := func() {
		t.Helper()
		resp, err := client.Get(publicURL + "/" + secret)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != 200 || string(body) != "/"+secret {
			t.Fatalf("through relay: %s %q %v", resp.Status, body, err)
		}
	}
	p := start(bind, local, "tls-demo")
	if !p.waitLine(t, ready, onlineWait) {
		t.Fatalf("no readiness record: %s\nfrps output:\n%s", p.out, server.out)
	}
	fetch()
	if !strings.Contains(proxy.wire.String(), host) || strings.Contains(proxy.wire.String(), secret) {
		t.Fatal("relay capture must contain the SNI but not the HTTP request or response")
	}
	duplicate := start(bind, local, "tls-demo")
	if duplicate.waitExit(t, 6*time.Second) == 0 || !strings.Contains(duplicate.stderr.String(), "registration rejected") || strings.Contains(duplicate.out.String(), ready) {
		t.Fatalf("occupied name did not fail closed: %s", duplicate.out)
	}
	fetch()
	p.stop(t)
	end := time.Now().Add(5 * time.Second)
	for {
		resp, err := client.Get(publicURL)
		if err != nil {
			break
		}
		_ = resp.Body.Close()
		if time.Now().After(end) {
			t.Fatal("stopped publication remains reachable")
		}
		time.Sleep(50 * time.Millisecond)
	}
	restarted := start(bind, local, "tls-demo")
	if !restarted.waitLine(t, ready, onlineWait) {
		t.Fatalf("restart did not return the same URL: %s", restarted.out)
	}
	fetch()
	restarted.stop(t)

	badBind, badHTTP := freePort(t), freePort(t)
	startFRPS(badBind, 0, badHTTP)
	bad := start(badBind, local, "tls-demo")
	if bad.waitExit(t, 6*time.Second) == 0 || !strings.Contains(bad.stderr.String(), "registration rejected") || strings.Contains(bad.out.String(), ready) {
		t.Fatalf("relay without HTTPS accepted TLS publication: %s", bad.out)
	}
	req, err := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/%s", badHTTP, secret), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatalf("unexpected HTTP path after failed TLS publication: %s", resp.Status)
	}
	t.Log("real frps: HTTPS body verified, relay capture contains SNI but no HTTP marker, duplicate rejected, URL unchanged on restart, bad HTTPS configuration leaves HTTP 404")
}

func publisherCertificate(t *testing.T, host string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{host},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool
}

type relayRecording struct {
	port string
	wire output
}

func recordRelay(t *testing.T, destination int) *relayRecording {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	r := &relayRecording{port: strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)}
	go func() {
		for {
			in, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer in.Close()
				out, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", destination))
				if err != nil {
					return
				}
				defer out.Close()
				done := make(chan struct{})
				go func() {
					_, _ = io.Copy(in, io.TeeReader(out, r.wire.writer()))
					_ = in.(*net.TCPConn).CloseWrite()
					close(done)
				}()
				_, _ = io.Copy(out, io.TeeReader(in, r.wire.writer()))
				_ = out.(*net.TCPConn).CloseWrite()
				<-done
			}()
		}
	}()
	return r
}
