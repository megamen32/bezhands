package bezhook

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/megamen32/gptadmin/bezhook/publisher/lease"
)

type TLSRequest struct {
	Port, PublicPort                  int
	Sub, TTL, Domain, Endpoint, Token string
}

type TLSPlan struct {
	Plan
	host   string
	public string
}

// ResolveTLS is deliberately separate from provider selection: it cannot
// select a provider or route that terminates the public TLS connection.
func ResolveTLS(req TLSRequest, fc fileConfig, env Env, sharedPort string) (TLSPlan, error) {
	var plan TLSPlan
	if err := ValidateSubdomain(req.Sub); err != nil {
		return plan, err
	}
	if req.Port < 1 || req.Port > 65535 || req.PublicPort < 1 || req.PublicPort > 65535 {
		return plan, errors.New("invalid local or public port")
	}
	token, domain, tlsName, endpoints, err := FleetSettings(fc, env)
	if err != nil {
		return plan, err
	}
	ttl, err := tlsTTL(first(req.TTL, fc.DefaultTTL, DefaultTTL.String()))
	if err != nil {
		return plan, err
	}
	plan.Reader = !HasFleetSettings(fc, env) && req.Endpoint == "" && req.Domain == "" && req.Token == ""
	opts := Options{Subdomain: req.Sub, OriginTLS: true, LocalHost: "127.0.0.1", LocalPort: req.Port, TTL: ttl}
	if plan.Reader {
		if !lease.TLSName(req.Sub) || ttl <= 0 || ttl > DefaultTTL || req.PublicPort != 443 {
			return plan, errors.New("shared TLS requires a tls-<label> name, public port 443, and a positive TTL up to 72h")
		}
		gateway, err := readerGateway(sharedPort)
		if err != nil {
			return plan, err
		}
		opts.Domain, opts.TLSServerName = DefaultDomain, gateway.Addr
		opts.Endpoints, opts.NamedReader = []Gateway{gateway}, true
	} else {
		if req.Endpoint != "" {
			endpoints, err = ParseEndpoints(req.Endpoint)
			if err != nil {
				return plan, err
			}
		} else if len(fc.Endpoints) == 0 && env.get("BEZHOOK_ENDPOINTS") == "" {
			return plan, errors.New("configure one explicit frps endpoint for TLS")
		}
		domain, token = first(req.Domain, domain), first(req.Token, token)
		if len(endpoints) != 1 || first(req.Domain, env.get("BEZHOOK_DOMAIN"), fc.Domain) == "" || token == "" {
			return plan, errors.New("own frps requires one endpoint, its public domain and a token")
		}
		if first(env.get("BEZHOOK_TLS_SERVER_NAME"), fc.TLSServerName) == "" {
			tlsName = domain
		}
		opts.Domain, opts.Token, opts.TLSServerName, opts.Endpoints = domain, token, tlsName, endpoints
	}
	plan.host = opts.Subdomain + "." + opts.Domain
	if err := validateTLSHostname(plan.host); err != nil {
		return plan, err
	}
	plan.Options = opts
	plan.Providers = []string{"frp"}
	plan.public = net.JoinHostPort(plan.host, strconv.Itoa(req.PublicPort))
	plan.URL = "https://" + plan.host
	if req.PublicPort != 443 {
		plan.URL = "https://" + plan.public
	}
	return plan, nil
}

func tlsTTL(raw string) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if _, err := strconv.ParseUint(raw, 10, 64); err == nil {
		raw += "h"
	}
	ttl, err := time.ParseDuration(raw)
	if err != nil || ttl < 0 {
		return 0, errors.New("invalid publication TTL (use e.g. 72h, 30m, or 0)")
	}
	return ttl, nil
}

func validateTLSHostname(domain string) error {
	if len(domain) > 253 || net.ParseIP(domain) != nil {
		return errors.New("invalid public DNS name")
	}
	for _, label := range strings.Split(domain, ".") {
		if err := ValidateSubdomain(label); err != nil {
			return errors.New("public domain must contain lowercase DNS labels")
		}
	}
	return nil
}

// RunTLS announces readiness only once frps accepts the route and a TLS
// handshake at the public address presents the local listener's certificate.
func RunTLS(ctx context.Context, plan TLSPlan, startup time.Duration, identity func() (string, error), ready func() error) error {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	start, deadline := context.WithTimeout(ctx, startup)
	defer deadline()
	opts := plan.Options
	local := net.JoinHostPort(opts.LocalHost, strconv.Itoa(opts.LocalPort))
	leaf, err := tlsPeer(start, local, plan.host, nil)
	if err != nil {
		return fmt.Errorf("local TLS listener not usable for %s: %w", plan.host, err)
	}
	if plan.Reader {
		opts.ReaderKey, err = identity()
		if err != nil {
			return err
		}
	}

	var expiry <-chan time.Time
	if opts.TTL > 0 {
		timer := time.NewTimer(opts.TTL)
		defer timer.Stop()
		expiry = timer.C
	}
	running := make(chan struct{})
	done := make(chan struct{})
	var once sync.Once
	go func() {
		defer close(done)
		err := RunFanout(ctx, opts, func(st GatewayState) {
			if st.Online {
				once.Do(func() { close(running) })
			}
		})
		if err == nil && ctx.Err() == nil {
			err = errors.New("TLS tunnel stopped")
		}
		stop(err)
	}()
	defer func() { stop(nil); <-done }()

	select {
	case <-running:
	case <-expiry:
		return errors.New("publication expired during startup")
	case <-start.Done():
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		return errors.New("TLS registration did not become ready before the startup timeout")
	}
	for {
		if _, err := tlsPeer(start, plan.public, plan.host, leaf); err == nil && start.Err() == nil {
			break
		}
		if !sleepCtx(start, 250*time.Millisecond) {
			if ctx.Err() != nil {
				return context.Cause(ctx)
			}
			return fmt.Errorf("public TLS handshake for %s did not reach the local certificate before the startup timeout", plan.URL)
		}
	}
	deadline()
	select {
	case <-expiry:
		return errors.New("publication expired during startup")
	default:
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if err := ready(); err != nil {
		return err
	}

	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-expiry:
		return nil
	}
}

// validateOriginCertificate decides whether the observed leaf proves origin
// readiness. A later certificate in the chain cannot satisfy the leaf pin.
func validateOriginCertificate(peers []*x509.Certificate, expected *x509.Certificate, host string, now time.Time) error {
	if len(peers) == 0 || peers[0] == nil {
		return errors.New("missing origin certificate")
	}
	leaf := peers[0]
	if expected != nil && !leaf.Equal(expected) {
		return errors.New("public endpoint did not present the origin certificate")
	}
	if now.Before(leaf.NotBefore) || now.After(leaf.NotAfter) {
		return errors.New("origin certificate is not currently valid")
	}
	return leaf.VerifyHostname(host)
}

func tlsPeer(ctx context.Context, addr, host string, expected *x509.Certificate) (*x509.Certificate, error) {
	// Authenticate the public route by pinning the local leaf. This checks
	// reachability to the origin key, not trust in a browser's CA store.
	dialer := tls.Dialer{
		NetDialer: &net.Dialer{Timeout: 2 * time.Second},
		Config: &tls.Config{
			MinVersion: tls.VersionTLS12, ServerName: host, InsecureSkipVerify: true,
			VerifyConnection: func(state tls.ConnectionState) error {
				return validateOriginCertificate(state.PeerCertificates, expected, host, time.Now())
			},
		},
	}
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	conn, err := dialer.DialContext(probe, "tcp", addr)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	return conn.(*tls.Conn).ConnectionState().PeerCertificates[0], nil
}
