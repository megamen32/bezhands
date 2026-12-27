package hub

import (
	"net/http"
)

// The handle names the Hub that authorized and issued the job. Its receipt
// remains deliverable to that Hub after it loses leadership.
func receiptUnavailable(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusServiceUnavailable, map[string]any{"detail": "task owner or receipt authorization unavailable", "retryable": true})
}

// Identify an enrolled voter over mutually authenticated private HTTPS. Public
// headers cannot select a physical executor, even when a Hub is behind a proxy.
func (s *Server) receiptPeerID(r *http.Request) string {
	if s.peerTLS == nil || r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.PeerCertificates) == 0 {
		return ""
	}
	found := ""
	for id, peer := range s.peerTLS.peers {
		if r.TLS.PeerCertificates[0].VerifyHostname(peer.ServerName) == nil {
			if found != "" {
				return ""
			}
			found = id
		}
	}
	return found
}

// Legacy replicated ledgers have a bounded projection. A scoped receipt on
// the accepting Hub must survive its ACK in full, including strings larger
// than the historical 64 KiB preview. Keep the existing secret redaction.
func (s *Server) persistedExecutorReceiptLocked(j *shellJob) (any, error) {
	value := redactSecretValues(j.Result, j.SecretValues)
	h, scoped, err := decodeOwnerHandle(j.ID)
	if err == nil && scoped && h.Kind == "task" && h.OwnerID == s.localReadbackOwnerIDLocked() {
		return value, nil
	}
	return boundPersistedResultWithLimit(compactPersistedOutputWithLimits(value, s.hubSettingIntLocked("receipt_string_max_bytes"), s.hubSettingIntLocked("receipt_spill_preview_bytes")), s.hubSettingIntLocked("receipt_result_max_bytes"))
}
