package hub

import (
	"net/http"
)

// withMemberAdmission routes a client request that reached an ordinary member to
// the Hub that owns shared state, and keeps node-local controls here.
func (s *Server) withMemberAdmission(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(nodePeerHopHeader) != "" && r.Header.Get("X-GPTAdmin-Offline-Owner") != "" {
			owner, target := r.Header.Get("X-GPTAdmin-Offline-Owner"), r.Header.Get("X-GPTAdmin-Offline-Target")
			s.mu.Lock()
			local := s.localReadbackOwnerIDLocked() == owner && s.localExecutors[target] != nil
			s.mu.Unlock()
			if r.Header.Get(nodePeerHopHeader) != "1" || !local {
				writeJSON(w, http.StatusForbidden, map[string]any{"detail": "peer destination does not own target", "executed": false})
				return
			}
		}
		// Drain, the turn to update and listener handoff are local to this process. Keep the configured
		// credential's ordinary deadline and audit independent of a stale
		// enrolled reader slot.
		local := map[string]http.HandlerFunc{
			"/admin/api/node/drain": s.nodeDrainHTTP, "/admin/api/node/handoff": s.nodeHandoffHTTP, updateTurnPath: s.updateTurnHTTP,
		}[r.URL.Path]
		if local != nil && s.cfg.AuthMode == "reader" &&
			isLoopbackServiceHost(stripPort(r.Host)) && isLoopbackServiceHost(stripPort(r.RemoteAddr)) &&
			r.Header.Get("X-Forwarded-For") == "" &&
			r.Header.Get(nodePeerHopHeader) == "" && r.Header.Get(memberIngressHeader) == "" &&
			s.cfg.CtlToken != "" && tokenMatches(r, s.cfg.CtlToken) {
			s.requireCtl(local)(w, r)
			return
		}
		if publicActionsSchemaRead(r) {
			next.ServeHTTP(w, r)
			return
		}
		if r.Header.Get(nodePeerHopHeader) == "1" && r.Header.Get("X-GPTAdmin-Offline-Owner") != "" {
			if fallback := s.memberOfflineShellFallback(r, next); fallback != nil {
				fallback(w, r)
				return
			}
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"detail": "offline peer admission unavailable", "executed": false})
			return
		}
		next.ServeHTTP(w, r)
	})
}
