package oauth

import (
	"testing"
	"time"
)

func TestLegacyAuthorizationUsable(t *testing.T) {
	now := time.Unix(1_000, 0)
	const resource = "https://child.example/mcp"
	for _, test := range []struct {
		name string
		want bool
		edit func(*Config, *clientRecord, *tokenRecord)
	}{
		{"usable", true, func(*Config, *clientRecord, *tokenRecord) {}},
		{"disabled", false, func(c *Config, _ *clientRecord, _ *tokenRecord) { c.Enabled = false }},
		{"missing token", false, func(_ *Config, _ *clientRecord, r *tokenRecord) { r.AccessToken = "" }},
		{"wrong resource", false, func(_ *Config, _ *clientRecord, r *tokenRecord) { r.Resource += "/other" }},
		{"wrong client", false, func(_ *Config, _ *clientRecord, r *tokenRecord) { r.ClientID += "-other" }},
		{"wrong scope", false, func(_ *Config, _ *clientRecord, r *tokenRecord) { r.Scope = "other" }},
		{"needs refresh", false, func(_ *Config, _ *clientRecord, r *tokenRecord) { r.ExpiresAt = now.Add(time.Second).Unix() }},
		{"explicit resource mismatch", false, func(c *Config, _ *clientRecord, _ *tokenRecord) { c.Resource = resource + "/other" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := Config{Enabled: true, Scope: "read write"}
			client := clientRecord{ClientID: "test-client", Resource: resource,
				Issuer: "https://issuer.example", TokenURL: "https://issuer.example/token"}
			record := tokenRecord{AccessToken: "fixture-token", ClientID: client.ClientID, Resource: resource,
				Issuer: client.Issuer, TokenURL: client.TokenURL, Scope: "write read extra",
				ExpiresAt: now.Add(time.Hour).Unix()}
			test.edit(&cfg, &client, &record)
			if got := legacyAuthorizationUsable(cfg, resource, client, record, now); got != test.want {
				t.Fatalf("usable=%t, want %t", got, test.want)
			}
		})
	}
}
