package hub

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"log"
	"os/exec"
	"strings"
	"time"

	"golang.org/x/crypto/acme"
	"golang.org/x/crypto/acme/autocert"
)

// Only the renewal worker talks to the CA. Handshakes keep using the last
// complete key pair while DNS propagates or the writer is unavailable.
func (c originTLSConfig) maintainOrigins(ctx context.Context, cache autocert.DirCache) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		for _, host := range c.Hosts {
			if ctx.Err() != nil {
				return
			}
			if err := c.renewOrigin(ctx, cache, host, time.Now()); err != nil {
				log.Printf("origin DNS-01 renewal for %s: %v", host, err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func originPair(data []byte, host string, now time.Time) (*tls.Certificate, error) {
	pair, err := tls.X509KeyPair(data, data)
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, err
	}
	if err = leaf.VerifyHostname(host); err != nil {
		return nil, err
	}
	if now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) {
		return nil, errors.New("origin certificate outside validity period")
	}
	pair.Leaf = leaf
	return &pair, nil
}

func cachedOrigin(ctx context.Context, cache autocert.DirCache, host string) (*tls.Certificate, error) {
	data, err := cache.Get(ctx, host)
	if err != nil {
		return nil, err
	}
	return originPair(data, host, time.Now())
}

func originAccount(ctx context.Context, cache autocert.DirCache) (*ecdsa.PrivateKey, error) {
	const name = "dns-account.key"
	data, err := cache.Get(ctx, name)
	if err == nil {
		return x509.ParseECPrivateKey(data)
	}
	if !errors.Is(err, autocert.ErrCacheMiss) {
		return nil, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	data, err = x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	return key, cache.Put(ctx, name, data)
}

func (c originTLSConfig) renewOrigin(parent context.Context, cache autocert.DirCache, host string, now time.Time) error {
	if !c.ACMETermsAccepted || host == "" || strings.ContainsAny(host, "/\\*:") || host == "dns-account.key" {
		return errors.New("invalid DNS-01 configuration")
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Minute)
	defer cancel()
	if pair, err := cachedOrigin(ctx, cache, host); err == nil && pair.Leaf.NotAfter.Sub(now) > pair.Leaf.NotAfter.Sub(pair.Leaf.NotBefore)/3 {
		return nil
	}
	account, err := originAccount(ctx, cache)
	if err != nil {
		return err
	}
	client := &acme.Client{Key: account, DirectoryURL: c.ACMEDirectory}
	if _, err = client.Register(ctx, &acme.Account{}, func(string) bool { return c.ACMETermsAccepted }); err != nil && !errors.Is(err, acme.ErrAccountAlreadyExists) {
		return err
	}
	order, err := client.AuthorizeOrder(ctx, acme.DomainIDs(host))
	if err != nil {
		return err
	}
	for _, url := range order.AuthzURLs {
		auth, err := client.GetAuthorization(ctx, url)
		if err != nil {
			return err
		}
		if auth.Identifier.Type != "dns" || auth.Identifier.Value != host || auth.Wildcard {
			return errors.New("unexpected DNS authorization")
		}
		if auth.Status == acme.StatusValid {
			continue
		}
		if err = c.solveDNS(ctx, client, host, url, auth.Challenges); err != nil {
			return err
		}
	}
	ready, err := client.WaitOrder(ctx, order.URI)
	if err != nil {
		return err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{DNSNames: []string{host}}, key)
	if err != nil {
		return err
	}
	certs, _, err := client.CreateOrderCert(ctx, ready.FinalizeURL, csr, true)
	if err != nil {
		return err
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}
	data := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})
	for _, cert := range certs {
		data = append(data, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert})...)
	}
	if _, err = originPair(data, host, time.Now()); err != nil {
		return err
	}
	return cache.Put(ctx, host, data)
}

func (c originTLSConfig) solveDNS(ctx context.Context, client *acme.Client, host, url string, challenges []*acme.Challenge) error {
	for _, ch := range challenges {
		if ch.Type != "dns-01" {
			continue
		}
		value, err := client.DNS01ChallengeRecord(ch.Token)
		if err != nil {
			return err
		}
		hook := func(ctx context.Context, action string) error {
			return c.runDNSHook(ctx, action, host, value)
		}
		defer func() {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
			defer cancel()
			if err := hook(cleanup, "cleanup"); err != nil {
				log.Printf("origin TXT cleanup for %s: %v", host, err)
			}
		}()
		if err = hook(ctx, "present"); err != nil {
			return err
		}
		if _, err = client.Accept(ctx, ch); err != nil {
			return err
		}
		_, err = client.WaitAuthorization(ctx, url)
		return err
	}
	return errors.New("CA did not offer DNS-01")
}

func (c originTLSConfig) runDNSHook(ctx context.Context, action, host, value string) error {
	cmd := exec.CommandContext(ctx, c.DNSHook, action, "_acme-challenge."+host, value)
	cmd.Env = append([]string{"PATH=/usr/bin:/bin"}, c.dnsHookEnv...)
	if !hasDNSHookSetting(cmd.Env, "GPTADMIN_ORIGIN_TLS_DNS_ZONE", "GPTADMIN_FRP_DNS_ZONE") {
		return errors.New("DNS hook requires GPTADMIN_ORIGIN_TLS_DNS_ZONE or GPTADMIN_FRP_DNS_ZONE")
	}
	provider := dnsHookSetting(cmd.Env, "GPTADMIN_ORIGIN_TLS_DNS_PROVIDER")
	if provider == "exec" {
		if dnsHookSetting(cmd.Env, "GPTADMIN_ORIGIN_TLS_DNS_EXEC") == "" {
			return errors.New("DNS hook requires GPTADMIN_ORIGIN_TLS_DNS_EXEC")
		}
	} else if !hasDNSHookSetting(cmd.Env, "GPTADMIN_FRP_DNS_SPACEWEB_CREDENTIALS_FILE", "GPTADMIN_FRP_DNS_CREDENTIALS_FILE", "GPTADMIN_ORIGIN_TLS_DNS_CREDENTIALS_FILE") {
		return errors.New("DNS hook requires GPTADMIN_FRP_DNS_SPACEWEB_CREDENTIALS_FILE, GPTADMIN_FRP_DNS_CREDENTIALS_FILE, or GPTADMIN_ORIGIN_TLS_DNS_CREDENTIALS_FILE")
	}
	if c.dnsWriter != nil {
		writer, reason := c.dnsWriter(ctx)
		if writer == "" {
			return errors.New("DNS writer unavailable: " + reason)
		}
		cmd.Env = append(cmd.Env, "GPTADMIN_DNS_WRITER="+writer)
	}
	return cmd.Run()
}

func dnsHookSetting(env []string, name string) string {
	for _, item := range env {
		if strings.HasPrefix(item, name+"=") {
			return strings.TrimPrefix(item, name+"=")
		}
	}
	return ""
}

func hasDNSHookSetting(env []string, names ...string) bool {
	for _, name := range names {
		if dnsHookSetting(env, name) != "" {
			return true
		}
	}
	return false
}
