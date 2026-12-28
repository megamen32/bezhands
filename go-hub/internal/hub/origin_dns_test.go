package hub

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/acme/autocert"
)

func TestCandidateDuringElection(t *testing.T) {
	s := ingressServer(t, &ingressMesh{coordinator: "b", roster: ingressRoster}, "c", 7)
	s.localExecutors = map[string]map[string]string{"shell:c": {"server_id": "id", "public_key": "key", "fingerprint": "pin"}}
	s.localExecutorTokens = map[string]string{"shell:c": "local"}
	if w := admit(s, "/register"); w.Code != 403 || w.Header().Get("X-GPTAdmin-Writer-Reason") == "" {
		t.Fatal("isolated candidate must refuse registration with a reason")
	}
	for _, tc := range []struct {
		path, body string
		want       int
	}{
		{"/mcp", `{"method":"tools/call","params":{"name":"exec","arguments":{}}}`, 204},
		{"/mcp", `{"method":"tools/call","params":{"name":"job","arguments":{"id":"x"}}}`, 204},
		{"/mcp-relay/call", `{"target":"shell:c","tool":"shell_exec","arguments":{"argv":["true"]}}`, 204},
		{"/mcp-relay/call", `{"target":"shell:c","tool":"shell_exec","arguments":{}}`, 503},
		{"/mcp", `{"method":"tools/call","params":{"name":"approve_pending_server"}}`, 503},
		{"/register", `{}`, 503},
	} {
		r := httptest.NewRequest("POST", "https://hub.example"+tc.path, strings.NewReader(tc.body))
		r.Header.Set("X-GPTAdmin-Expected-Writer", "independent")
		w := httptest.NewRecorder()
		s.withLocalIngressReadiness(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })).ServeHTTP(w, r)
		if w.Code != tc.want || tc.want == 503 && !strings.Contains(w.Body.String(), "reason") {
			t.Errorf("%s: %d %s", tc.path, w.Code, w.Body.String())
		}
	}
}

func TestOriginDNSRenewal(t *testing.T) {
	dir := t.TempDir()
	hook := dir + "/dns"
	if err := os.WriteFile(hook, []byte(`#!/bin/sh
echo "$@" >> "$0.log"
env | sort > "$0.env"
`), 0700); err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var issued atomic.Int64
	var valid atomic.Bool
	var chain atomic.Value
	ca := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		w.Header().Set("Replay-Nonce", "bm9uY2U")
		switch r.URL.Path {
		case "/":
			fmt.Fprintf(w, `{"newNonce":"%[1]s/nonce","newAccount":"%[1]s/account","newOrder":"%[1]s/new"}`, base)
		case "/nonce":
			w.WriteHeader(200)
		case "/account":
			w.Header().Set("Location", base+"/acct")
			w.WriteHeader(201)
			fmt.Fprint(w, `{"status":"valid"}`)
		case "/new":
			w.Header().Set("Location", base+"/order")
			w.WriteHeader(201)
			fmt.Fprintf(w, `{"status":"pending","authorizations":["%[1]s/auth"],"finalize":"%[1]s/sign"}`, base)
		case "/auth":
			if valid.Swap(false) {
				fmt.Fprint(w, `{"status":"valid"}`)
				return
			}
			fmt.Fprintf(w, `{"status":"pending","identifier":{"type":"dns","value":"hub.example"},"challenges":[{"type":"dns-01","url":"%s/check","token":"challenge"}]}`, base)
		case "/check":
			log, _ := os.ReadFile(hook + ".log")
			lines := strings.Split(strings.TrimSpace(string(log)), "\n")
			if !strings.HasPrefix(lines[len(lines)-1], "present _acme-challenge.hub.example ") {
				t.Error("missing TXT")
			}
			valid.Store(true)
			fmt.Fprint(w, `{"status":"valid","type":"dns-01"}`)
		case "/order":
			fmt.Fprintf(w, `{"status":"ready","finalize":"%s/sign"}`, base)
		case "/sign":
			var msg struct{ Payload string }
			json.NewDecoder(r.Body).Decode(&msg)
			raw, _ := base64.RawURLEncoding.DecodeString(msg.Payload)
			var body struct{ CSR string }
			json.Unmarshal(raw, &body)
			der, _ := base64.RawURLEncoding.DecodeString(body.CSR)
			csr, e := x509.ParseCertificateRequest(der)
			if e != nil || csr.CheckSignature() != nil {
				t.Error("bad CSR")
				w.WriteHeader(400)
				return
			}
			n := issued.Add(1)
			life := 90 * 24 * time.Hour
			if n == 1 {
				life = 10 * time.Minute
			}
			cert := &x509.Certificate{SerialNumber: big.NewInt(n), DNSNames: csr.DNSNames, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(life)}
			data, e := x509.CreateCertificate(rand.Reader, cert, cert, csr.PublicKey, key)
			if e != nil {
				t.Error(e)
			}
			chain.Store(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: data}))
			fmt.Fprintf(w, `{"status":"valid","certificate":"%s/cert"}`, base)
		case "/cert":
			w.Write(chain.Load().([]byte))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ca.Close()
	env := map[string]string{"GPTADMIN_ORIGIN_TLS_HOSTS": "hub.example", "GPTADMIN_ORIGIN_TLS_ACME_TERMS": "accepted", "GPTADMIN_ORIGIN_TLS_ACME_DIRECTORY": ca.URL, "GPTADMIN_ORIGIN_TLS_DNS_HOOK": hook,
		"GPTADMIN_ORIGIN_TLS_DNS_ZONE": "example", "GPTADMIN_ORIGIN_TLS_DNS_PROVIDER": "spaceweb", "GPTADMIN_FRP_DNS_SPACEWEB_CREDENTIALS_FILE": "/fake/credentials", "UNRELATED_SECRET": "must-not-leak"}
	cfg, err := originTLSFromEnv(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []int64{1, 2, 2} {
		c, e := cfg.tlsConfig(dir)
		if e != nil {
			t.Fatal(e)
		}
		if e = cfg.renewOrigin(t.Context(), autocert.DirCache(dir), "hub.example", time.Now()); e != nil {
			t.Fatal(e)
		}
		pair, e := c.GetCertificate(&tls.ClientHelloInfo{ServerName: "hub.example"})
		if e != nil {
			t.Fatal(e)
		}
		leaf, e := x509.ParseCertificate(pair.Certificate[0])
		if e != nil || leaf.SerialNumber.Int64() != want {
			t.Fatalf("want serial %d: %v", want, e)
		}
	}
	log, _ := os.ReadFile(hook + ".log")
	childEnv, _ := os.ReadFile(hook + ".env")
	if !strings.Contains(string(childEnv), "GPTADMIN_ORIGIN_TLS_DNS_ZONE=example") || !strings.Contains(string(childEnv), "GPTADMIN_ORIGIN_TLS_DNS_PROVIDER=spaceweb") || !strings.Contains(string(childEnv), "GPTADMIN_FRP_DNS_SPACEWEB_CREDENTIALS_FILE=/fake/credentials") || strings.Contains(string(childEnv), "UNRELATED_SECRET") {
		t.Fatalf("unexpected hook environment: %s", childEnv)
	}
	lines := strings.Split(strings.TrimSpace(string(log)), "\n")
	if len(lines) != 4 || lines[1] != "cleanup"+strings.TrimPrefix(lines[0], "present") || lines[3] != "cleanup"+strings.TrimPrefix(lines[2], "present") {
		t.Fatal("TXT cleanup mismatch")
	}
}

func TestOriginDNSHookGetsOnlyItsConfiguredEnvironment(t *testing.T) {
	dir := t.TempDir()
	seen := filepath.Join(dir, "provider-env")
	transport := filepath.Join(dir, "transport")
	if err := os.WriteFile(transport, []byte("#!/bin/sh\nenv > '"+seen+"'\nprintf '%s\\n' '{\"result\":[]}'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		"GPTADMIN_ORIGIN_TLS_DNS_ZONE": "example", "GPTADMIN_ORIGIN_TLS_DNS_PROVIDER": "spaceweb",
		"GPTADMIN_ORIGIN_TLS_DNS_TRANSPORT": transport, "GPTADMIN_FRP_DNS_SPACEWEB_CREDENTIALS_FILE": "/fake/creds",
		"UNRELATED_SECRET": "must-not-leak",
	}
	cfg := &originTLSConfig{DNSHook: filepath.Join("..", "..", "..", "scripts", "gptadmin_origin_dns.py")}
	for name, value := range env {
		if name != "UNRELATED_SECRET" {
			cfg.dnsHookEnv = append(cfg.dnsHookEnv, name+"="+value)
		}
	}
	if err := cfg.runDNSHook(t.Context(), "cleanup", "hub.example", "challenge"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(seen)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"GPTADMIN_ORIGIN_TLS_DNS_ZONE=example", "GPTADMIN_ORIGIN_TLS_DNS_PROVIDER=spaceweb", "GPTADMIN_FRP_DNS_SPACEWEB_CREDENTIALS_FILE=/fake/creds"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("hook provider did not receive %q", want)
		}
	}
	if strings.Contains(string(got), "UNRELATED_SECRET") {
		t.Fatal("unrelated environment leaked into DNS provider")
	}
}
