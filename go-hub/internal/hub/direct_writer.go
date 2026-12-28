package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"time"
)

// memberWriterCandidates names the public addresses of the hubs that may lead,
// for clients that lose the one they use. Each candidate of the signed list
// states its own address over MeshD, which proves who speaks. An ordinary
// member's address never gets in: a client sends its key to an address from
// this list. Until every candidate has been heard the answer is nil, and a
// client keeps the list it has.
func (s *Server) memberWriterCandidates() []string {
	if s.ordered == nil {
		return nil
	}
	urls := []string{}
	add := func(raw string) {
		if origin := validatedPinnedWriterOrigin(raw); origin != "" && !slices.Contains(urls, origin) {
			urls = append(urls, origin)
		}
	}
	members := s.ordered.RosterState().Members
	for id := range members {
		if id == s.ordered.id {
			add(s.cfg.NodePublicURL)
			continue
		}
		var met bool
		s.ordered.sync.with(id, func(p *orderedPeerSync) {
			if met = p.met; met {
				add(p.url)
			}
		})
		if !met {
			return nil
		}
	}
	if len(members) == 0 {
		return nil
	}
	slices.Sort(urls)
	return urls
}

// findMemberWriter looks for the present coordinator at the addresses the last
// one named. It asks without the client's key.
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

// routedIdentityLocked is the client's identity with the address it uses now,
// which differs from the saved one while that does not answer. Callers hold mu.
func (s *Server) routedIdentityLocked() nodeIdentity {
	if s.nodeIdentity == nil {
		return nodeIdentity{}
	}
	identity := *s.nodeIdentity
	if s.memberRoute != "" {
		identity.WriterURL = s.memberRoute
	}
	return identity
}
