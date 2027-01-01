package bezhook

import (
	"crypto/x509"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestOriginCertificateReadiness(t *testing.T) {
	const host = "app.example"
	start := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	leaf := &x509.Certificate{Raw: []byte("origin"), DNSNames: []string{host}, NotBefore: start, NotAfter: end}
	other := &x509.Certificate{Raw: []byte("other"), DNSNames: []string{host}, NotBefore: start, NotAfter: end}
	chain := []*x509.Certificate{leaf, other}
	for _, tc := range []struct {
		name      string
		peers     []*x509.Certificate
		expected  *x509.Certificate
		hostname  string
		now       time.Time
		wantError string
	}{
		{"missing leaf", nil, leaf, host, start, "missing origin certificate"},
		{"absent leaf", []*x509.Certificate{nil, leaf}, leaf, host, start, "missing origin certificate"},
		{"local observation", chain, nil, host, start, ""},
		{"pinned, inclusive notBefore", chain, leaf, host, start, ""},
		{"pinned, inclusive notAfter", chain, leaf, host, end, ""},
		{"not yet valid", chain, leaf, host, start.Add(-time.Nanosecond), "not currently valid"},
		{"expired", chain, leaf, host, end.Add(time.Nanosecond), "not currently valid"},
		{"wrong leaf, even with correct pin in chain", []*x509.Certificate{other, leaf}, leaf, host, start, "did not present the origin certificate"},
		{"wrong hostname, even with correct pin", chain, leaf, "different.example", start, "hostname"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateOriginCertificate(tc.peers, tc.expected, tc.hostname, tc.now)
			switch tc.wantError {
			case "":
				if err != nil {
					t.Fatal(err)
				}
			case "hostname":
				var hostnameErr x509.HostnameError
				if !errors.As(err, &hostnameErr) {
					t.Fatalf("want hostname error; got %v", err)
				}
			default:
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("want error containing %q; got %v", tc.wantError, err)
				}
			}
		})
	}
}
