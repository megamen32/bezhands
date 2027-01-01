package oauth

import (
	"slices"
	"strings"
	"time"
)

// HasUsableLegacyAuthorization is a local, non-mutating check used before
// retiring a macOS client. Merely configuring OAuth, or storing a token for a
// different resource under the same ref, cannot establish a replacement.
// Do not refresh, discover, authorize, or expose token material here.
func (m *Manager) HasUsableLegacyAuthorization(ref, childURL string, cfg Config) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.loadLocked() != nil {
		return false
	}
	record, ok := m.state.Tokens[ref]
	client, registered := m.state.Clients[ref]
	return ok && registered && legacyAuthorizationUsable(cfg, childURL, client, record, time.Now())
}

func legacyAuthorizationUsable(cfg Config, childURL string, client clientRecord, record tokenRecord, now time.Time) bool {
	resource := firstNonEmpty(cfg.Resource, childURL)
	if !cfg.Enabled || !validHTTPURL(resource, true) || record.AccessToken == "" ||
		record.Resource != resource || client.Resource != resource ||
		client.ClientID == "" || client.ClientID != record.ClientID ||
		client.Issuer == "" || client.Issuer != record.Issuer ||
		client.TokenURL == "" || client.TokenURL != record.TokenURL ||
		!strings.EqualFold(firstNonEmpty(record.TokenType, "Bearer"), "Bearer") ||
		(record.ExpiresAt != 0 && record.ExpiresAt <= now.Add(refreshSkew).Unix()) {
		return false
	}
	granted := strings.Fields(record.Scope)
	for _, required := range strings.Fields(cfg.Scope) {
		if !slices.Contains(granted, required) {
			return false
		}
	}
	return true
}
