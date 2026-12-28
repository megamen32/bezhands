package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// Only the enrolled hub list is trusted for discovery. Ordinary members
// advertise their own endpoints and must never receive the client's key.
func (s *Server) findMemberWriter(failed, reason string) {
	s.memberProblem.Store(&reason)
	source := s.authSource()
	if source == "" || s.cfg.AuthMode != "reader" || s.ordered != nil || s.cfg.NodeWriterConnectTo != "" {
		return
	}
	s.mu.Lock()
	identity := *s.nodeIdentity
	s.mu.Unlock()
	if identity.WriterID != source || len(identity.WriterCandidates) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client := &http.Client{CheckRedirect: refuseNodeRedirect}
	seen := map[string]bool{failed: true, "": true}
	for _, raw := range append([]string{identity.WriterURL}, identity.WriterCandidates...) {
		origin := validatedPinnedWriterOrigin(raw)
		if seen[origin] {
			continue
		}
		seen[origin] = true
		probe, stop := context.WithTimeout(ctx, time.Second)
		body, err := doNodeJSONContext(probe, client, http.MethodGet, origin+"/healthz", "", nil, 64<<10)
		stop()
		var health struct {
			OK      bool   `json:"ok"`
			Role    string `json:"role"`
			Source  string `json:"control_source"`
			Ordered struct {
				Writable bool `json:"writable"`
			} `json:"ordered"`
		}
		if err != nil || json.Unmarshal(body, &health) != nil || !health.OK || health.Role != "writer" || !health.Ordered.Writable {
			continue
		}
		if health.Source != source {
			mismatch := "candidate control source differs from enrolled writer"
			s.memberProblem.Store(&mismatch)
			continue
		}
		// Never replay a heartbeat. The next scheduled one must confirm the
		// source before the queue and WebSocket switch to this route.
		s.memberCandidate = origin
		return
	}
}
