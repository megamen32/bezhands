package blackbox_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zeebo/blake3"
)

func authorityFixtureAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

func authorityFixturePut(t *testing.T, path string, data []byte) string {
	t.Helper()
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func authorityFixtureKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func authorityFixtureCert(t *testing.T, key ed25519.PrivateKey, count int64, usage x509.ExtKeyUsage, ca *x509.Certificate, signer ed25519.PrivateKey) (*x509.Certificate, []byte, []byte) {
	t.Helper()
	now := time.Now()
	template := &x509.Certificate{SerialNumber: big.NewInt(count), NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature}
	if ca == nil {
		template.IsCA = true
		template.KeyUsage |= x509.KeyUsageCertSign
		ca, signer = template, key
	} else {
		template.ExtKeyUsage = []x509.ExtKeyUsage{usage}
		template.DNSNames = []string{"fixture-executor.test"}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca, key.Public(), signer)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private})
}

func authorityFixtureRun(t *testing.T, binary string, env []string, args ...string) []byte {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), binary, args...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %v: %s", args[:1], err, out)
	}
	return out
}

func authorityFixtureStart(t *testing.T, binary, addr string, env []string) func() {
	t.Helper()
	logFile, err := os.CreateTemp(t.TempDir(), "executor-log-")
	if err != nil {
		t.Fatal(err)
	}
	defer logFile.Close()
	cmd := exec.Command(binary)
	cmd.Env, cmd.Stdout, cmd.Stderr = env, logFile, logFile
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	stop := func() {
		_ = cmd.Process.Signal(os.Interrupt)
		select {
		case <-done:
		case <-time.After(4 * time.Second):
			_ = cmd.Process.Kill()
			<-done
			t.Error("executor did not stop gracefully")
		}
	}
	t.Cleanup(stop)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			conn.Close()
			return stop
		}
		select {
		case <-done:
			raw, _ := os.ReadFile(logFile.Name())
			t.Fatalf("executor exited before listening: %s", raw)
		case <-time.After(15 * time.Millisecond):
		}
	}
	t.Fatal("executor did not listen")
	return stop
}

func authorityFixtureCommand(t *testing.T, key ed25519.PrivateKey, executor, effect string, sequence int) []byte {
	t.Helper()
	marshal := func(value any) []byte {
		var out bytes.Buffer
		enc := json.NewEncoder(&out)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(value); err != nil {
			t.Fatal(err)
		}
		return bytes.TrimSuffix(out.Bytes(), []byte{'\n'})
	}
	base := map[string]any{
		"action": "literal_argv", "args": map[string]any{"argv": []string{
			"/bin/sh", "-c", "printf x >> \"$1\"; printf addressed", "fixture", effect,
		}},
		"domain": "fixture-domain", "executor": executor, "profile": "native-shell-argv/jcs-1",
		"subject": hex.EncodeToString(key.Public().(ed25519.PublicKey)), "tool": "shell_exec", "type": "bza/native-command-v1",
	}
	hash := blake3.Sum256(marshal(base))
	base["type"] = "bza/native-op-v1"
	base["client_seq"], base["id"] = strconv.Itoa(sequence), fmt.Sprintf("%032x", sequence)
	base["command_hash"] = hex.EncodeToString(hash[:])
	body := marshal(base)
	return marshal(map[string]string{
		"operation_b64": base64.StdEncoding.EncodeToString(body),
		"signature_b64": base64.StdEncoding.EncodeToString(ed25519.Sign(key, body)),
	})
}

func TestSignedExecutorAuthorityWithoutHub(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "shellmcp-go")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "../cmd/shellmcp-go")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build ShellMCP: %v: %s", err, out)
	}
	dir := t.TempDir()
	addr := authorityFixtureAddr(t)
	_, port, _ := net.SplitHostPort(addr)
	identity := filepath.Join(dir, "identity")
	if err := os.Mkdir(identity, 0700); err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "SHELL_HOST=127.0.0.1",
		"SHELL_PORT=" + port, "SHELLMCP_QUEUE=0", "SHELLMCP_NAME=fixture-executor", "SHELLMCP_IDENTITY_DIR=" + identity,
		"SHELLMCP_SPOOL_DIR=" + filepath.Join(dir, "spool"), "SHELLMCP_SELF_REPAIR_DISABLE=1",
		"SHELLMCP_OPERATION_SEQUENCE_V1=1", "SHELL_DEFAULT_USER=" + os.Getenv("USER"), "EXEC_TIMEOUT=3"}
	authorityFixtureStart(t, binary, addr, env)()
	var ident struct {
		ID string `json:"server_id"`
	}
	raw, err := os.ReadFile(filepath.Join(identity, "shellmcp_identity.json"))
	if err != nil || json.Unmarshal(raw, &ident) != nil || ident.ID == "" {
		t.Fatal("executor identity unavailable", err)
	}

	owner, author := authorityFixtureKey(t), authorityFixtureKey(t)
	encodePub := func(k ed25519.PrivateKey) string {
		return base64.RawURLEncoding.EncodeToString(k.Public().(ed25519.PublicKey))
	}
	signer := authorityFixturePut(t, filepath.Join(dir, "owner"), owner.Seed())
	base := []string{"--owner-seed-file", signer, "--executor", ident.ID, "--domain", "fixture-domain", "--subject", encodePub(author)}
	granted := authorityFixtureRun(t, binary, env, append(append([]string{"issue-v06-rights"}, base...), "--version", "1",
		"--allow", "shell_exec/bza-native-v1:literal_argv", "--effect-class", "unknown", "--not-after", time.Now().UTC().Add(time.Hour).Format(time.RFC3339))...)
	prior := authorityFixturePut(t, filepath.Join(dir, "grant"), granted)
	revoked := authorityFixtureRun(t, binary, env, append(append([]string{"revoke-v06-rights"}, base...),
		"--version", "2", "--previous", prior)...)
	anchor := strings.TrimSpace(string(authorityFixtureRun(t, binary, env, "install-v06-rights",
		"--identity-dir", identity, "--domain", "fixture-domain", "--owner-public-key", encodePub(owner), "--signed-rights", prior)))

	caKey := authorityFixtureKey(t)
	ca, caPEM, _ := authorityFixtureCert(t, caKey, 1, 0, nil, nil)
	_, serverPEM, serverKey := authorityFixtureCert(t, authorityFixtureKey(t), 2, x509.ExtKeyUsageServerAuth, ca, caKey)
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(caPEM)
	makeClient := func(key ed25519.PrivateKey, serial int64) *http.Client {
		_, cert, private := authorityFixtureCert(t, key, serial, x509.ExtKeyUsageClientAuth, ca, caKey)
		pair, err := tls.X509KeyPair(cert, private)
		if err != nil {
			t.Fatal(err)
		}
		return &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true,
			TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "fixture-executor.test", Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS13}}}
	}
	authorClient, ownerClient := makeClient(author, 3), makeClient(owner, 4)
	env = append(env, "SHELLMCP_V06_AUTHORITY_ANCHOR="+anchor, "SHELLMCP_ORIGINAL_ENABLED=1",
		"SHELLMCP_ORIGINAL_ADDRESSED=1", "SHELLMCP_ORIGINAL_LISTEN="+addr, "SHELLMCP_ORIGINAL_MAX_FRAME_BYTES=131072",
		"SHELLMCP_ORIGINAL_TIMEOUT=4s", "SHELLMCP_ORIGINAL_CERT_FILE="+authorityFixturePut(t, filepath.Join(dir, "cert"), serverPEM),
		"SHELLMCP_ORIGINAL_KEY_FILE="+authorityFixturePut(t, filepath.Join(dir, "key"), serverKey),
		"SHELLMCP_ORIGINAL_CLIENT_CA_FILE="+authorityFixturePut(t, filepath.Join(dir, "ca"), caPEM))
	stop := authorityFixtureStart(t, binary, addr, env)
	call := func(client *http.Client, path string, body []byte, status int) []byte {
		t.Helper()
		resp, err := client.Post("https://"+addr+path, "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != status {
			t.Fatalf("%s: status = %d, want %d; reply %s (%v)", path, resp.StatusCode, status, raw, err)
		}
		return raw
	}
	const command, rights = "/v06/command", "/v06/rights"
	effect := filepath.Join(dir, "effect")
	first := authorityFixtureCommand(t, author, ident.ID, effect, 1)
	call(ownerClient, command, first, 403)
	out := call(authorClient, command, first, 200)
	if !bytes.Contains(out, []byte(`"stdout":"addressed"`)) || !bytes.Contains(out, []byte(`"returncode":0`)) {
		t.Fatalf("command result not verified: %s", out)
	}
	call(authorClient, command, first, 200)
	call(authorClient, "/v06/receipt/ack", first, 204)
	call(ownerClient, rights, revoked, 204)
	stop()
	authorityFixtureStart(t, binary, addr, env)
	call(ownerClient, rights, granted, 403)
	call(ownerClient, rights, revoked, 204)
	call(authorClient, command, first, 403)
	call(authorClient, command, authorityFixtureCommand(t, author, ident.ID, effect, 2), 403)
	if got, err := os.ReadFile(effect); string(got) != "x" || err != nil {
		t.Fatalf("command did not execute exactly once: got %q (%v)", got, err)
	}
}
