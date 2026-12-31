package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/authority/originalenvelope"
	"github.com/megamen32/gptadmin/go-shellmcp/operationwire"
)

func signV06Command(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("sign-v06-command", flag.ContinueOnError)
	seed := fs.String("author-seed-file", "", "private file containing the author's 32-byte raw Ed25519 seed")
	domain := fs.String("domain", "", "addressed executor's rights domain")
	executor := fs.String("executor", "", "addressed executor's server ID")
	id := fs.String("operation-id", "", "caller-chosen 32 lowercase hexadecimal digits, stable for this operation")
	seq := fs.Uint64("sequence", 0, "positive sequence in this author/executor stream, stable for this operation")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "Usage: shellmcp-go sign-v06-command [flags] -- PROGRAM [ARG ...]")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	idBytes, err := hex.DecodeString(*id)
	if err != nil || len(idBytes) != 16 || hex.EncodeToString(idBytes) != *id ||
		*seed == "" || *domain == "" || *executor == "" || *seq == 0 || fs.NArg() == 0 {
		return errors.New("author-seed-file, domain, executor, operation-id, sequence and argv required; see --help")
	}
	key, err := readV06OwnerKey(*seed)
	if err != nil {
		return err
	}
	defer clear(key)
	author := originalenvelope.PublicKey(key.Public().(ed25519.PublicKey))
	frame, err := originalenvelope.SignNative(key, *domain, *executor, author, fs.Args(), [16]byte(idBytes), *seq)
	if err != nil {
		return err
	}
	_, err = out.Write(frame)
	return err
}

func v06DeliveryRoute(action string) (string, int, int64) {
	switch action {
	case "command":
		return "/v06/command", http.StatusOK, operationwire.OriginalCommandMaxBytes
	case "receipt":
		return "/v06/receipt", http.StatusOK, operationwire.OriginalCommandMaxBytes
	case "ack":
		return "/v06/receipt/ack", http.StatusNoContent, operationwire.OriginalCommandMaxBytes
	case "rights":
		return "/v06/rights", http.StatusNoContent, 1 << 20 // Addressed ingress frame ceiling.
	default:
		return "", 0, 0
	}
}

func readV06DeliveryFile(path string, limit int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 || int64(len(raw)) > limit {
		return nil, errors.New("empty or oversized v0.6 input file")
	}
	return raw, nil
}

func pinnedV06Executor(raw []byte, client tls.Certificate) (*tls.Config, error) {
	block, rest := pem.Decode(raw)
	if block == nil || block.Type != "CERTIFICATE" || len(bytes.TrimSpace(rest)) != 0 {
		return nil, errors.New("expected exactly one pinned executor certificate in PEM format")
	}
	pin, err := x509.ParseCertificate(block.Bytes)
	if err != nil || len(pin.DNSNames) != 1 || net.ParseIP(pin.DNSNames[0]) != nil ||
		!strings.Contains(pin.DNSNames[0], ".") || strings.Contains(pin.DNSNames[0], "*") {
		return nil, errors.New("pinned executor certificate must have one concrete DNS name for routing")
	}
	roots := x509.NewCertPool()
	roots.AddCert(pin)
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		ServerName:   pin.DNSNames[0],
		RootCAs:      roots,
		Certificates: []tls.Certificate{client},
		VerifyConnection: func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) == 0 || !bytes.Equal(state.PeerCertificates[0].Raw, pin.Raw) {
				return errors.New("TLS peer is not the pinned executor")
			}
			return nil
		},
	}, nil
}

func v06GatewayURL(gateway, path string) (string, error) {
	host, port, err := net.SplitHostPort(gateway)
	n, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || portErr != nil || n == 0 || host == "" || strings.ContainsAny(host, "/?#@% \t\r\n") {
		return "", errors.New("gateway must be a host:port")
	}
	u := url.URL{Scheme: "https", Host: gateway, Path: path}
	return u.String(), nil
}

func sendV06(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("send-v06", flag.ContinueOnError)
	gateway := fs.String("gateway", "", "public gateway host:port (or the executor's own TLS listener)")
	executor := fs.String("executor-cert", "", "trusted PEM leaf certificate of the executor, not of the gateway")
	cert := fs.String("client-cert", "", "client TLS certificate in PEM")
	key := fs.String("client-key", "", "private client TLS key in PEM")
	frame := fs.String("frame", "", "file containing the exact signed command or rights update")
	timeout := fs.Duration("timeout", 0, "explicit positive delivery deadline (Go duration)")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "Usage: shellmcp-go send-v06 [flags] command|receipt|ack|rights")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	path, accepted, limit := v06DeliveryRoute(fs.Arg(0))
	if fs.NArg() != 1 || path == "" || *executor == "" || *cert == "" || *key == "" || *frame == "" || *timeout <= 0 {
		return errors.New("choose one action and supply the gateway, executor certificate, TLS client files, signed frame and timeout; see --help")
	}
	endpoint, err := v06GatewayURL(*gateway, path)
	if err != nil {
		return err
	}
	body, err := readV06DeliveryFile(*frame, limit)
	if err != nil {
		return err
	}
	rawPin, err := readV06DeliveryFile(*executor, 64<<10)
	if err != nil {
		return err
	}
	client, err := tls.LoadX509KeyPair(*cert, *key)
	if err != nil {
		return err
	}
	config, err := pinnedV06Executor(rawPin, client)
	if err != nil {
		return err
	}
	h := http.Client{
		Timeout: *timeout,
		// Do not use environment proxy settings, redirects, or replay.
		Transport:     &http.Transport{TLSClientConfig: config, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := h.Do(req)
	if err != nil {
		return fmt.Errorf("delivery not confirmed; keep the signed frame: %w", err)
	}
	defer resp.Body.Close()
	n, err := io.Copy(out, resp.Body)
	if err != nil {
		return fmt.Errorf("reply incomplete; keep the signed frame: %w", err)
	}
	if resp.StatusCode != accepted {
		return fmt.Errorf("executor refused confirmation: HTTP %d", resp.StatusCode)
	}
	if accepted == http.StatusOK && n == 0 {
		return errors.New("empty executor receipt; keep the signed frame")
	}
	return nil
}
