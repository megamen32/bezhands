package hub

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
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
	urls, all := s.candidateURLs()
	if !all {
		return nil
	}
	return urls
}

// candidateURLs lists the addresses that the candidates heard so far state for
// themselves, and whether that is every candidate of the signed list.
func (s *Server) candidateURLs() ([]string, bool) {
	urls := []string{}
	members := s.ordered.RosterState().Members
	all := len(members) > 0
	for id := range members {
		origin, met := s.candidateURL(id)
		all = all && met
		if origin != "" && !slices.Contains(urls, origin) {
			urls = append(urls, origin)
		}
	}
	slices.Sort(urls)
	return urls, all
}

func (s *Server) candidateURL(id string) (origin string, met bool) {
	if id == s.ordered.id {
		return validatedPinnedWriterOrigin(s.cfg.NodePublicURL), true
	}
	s.ordered.sync.with(id, func(p *orderedPeerSync) { origin, met = validatedPinnedWriterOrigin(p.url), p.met })
	return origin, met
}

// sharedWriterURL is the address members keep for the coordinator. A successor
// holds its own address there, and a member that keeps it is cut off as soon as
// the role moves on. So it answers with the address it uses as a member itself,
// unless that is some candidate's own as well.
func (s *Server) sharedWriterURL(enrolled string) string {
	if s.ordered == nil {
		return enrolled
	}
	s.mu.Lock()
	var known string
	if s.nodeIdentity != nil && s.nodeIdentity.WriterID == s.authSource() {
		known = validatedPinnedWriterOrigin(s.nodeIdentity.WriterURL)
	}
	s.mu.Unlock()
	own, _ := s.candidateURLs()
	if known != "" && slices.Contains(own, validatedPinnedWriterOrigin(enrolled)) && !slices.Contains(own, known) {
		return known
	}
	return enrolled
}

// coordinatorURL is the address of the coordinator that this voter sees over
// MeshD, and whether there is another node to look for at all.
func (s *Server) coordinatorURL() (string, bool) {
	owner := s.ordered.view().Roles["coordinator"].Owner
	if owner == "" || owner == s.ordered.id || !s.ordered.RosterState().Members[owner] {
		return "", false
	}
	origin, _ := s.candidateURL(owner)
	return origin, true
}

// findMemberWriter looks for the present coordinator. A voter knows its address
// over MeshD; a client tries the shared address, the one it was set up with and
// those the last coordinator named. It asks without the node's key.
func (s *Server) findMemberWriter(failed, reason string) {
	s.memberProblem.Store(&reason)
	source := s.authSource()
	if source == "" || !s.orderedVoter() && (s.cfg.AuthMode != "reader" || s.ordered != nil) {
		return
	}
	s.mu.Lock()
	identity, configured := *s.nodeIdentity, s.configuredWriterOriginLocked()
	s.mu.Unlock()
	if identity.WriterID != source {
		return
	}
	places := append([]string{identity.WriterURL, s.cfg.NodeSeedURL}, identity.WriterCandidates...)
	if s.orderedVoter() {
		coordinator, elsewhere := s.coordinatorURL()
		if !elsewhere {
			return
		}
		places = append([]string{coordinator}, places...)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pinned := newNodeMembershipClient(s.cfg.NodeWriterConnectTo, nil)
	pinned.CheckRedirect = refuseNodeRedirect
	defer pinned.CloseIdleConnections()
	seen := map[string]bool{failed: true, "": true}
	for _, raw := range places {
		origin := validatedPinnedWriterOrigin(raw)
		if seen[origin] {
			continue
		}
		seen[origin] = true
		client := pinned
		if origin != configured {
			client = &http.Client{CheckRedirect: refuseNodeRedirect}
		}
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
		// The next heartbeat must confirm the source before the queue and the
		// WebSocket switch to this route.
		if origin == configured {
			s.foundWriter.Store(nil)
		} else {
			s.foundWriter.Store(dialAddress(origin))
		}
		s.memberCandidate = origin
		return
	}
}

// releaseMemberConns sends members to the next coordinator as soon as this node
// is no longer one. A connection with a call under way stays until the next
// keepalive, so the call can still bring its answer.
func (s *Server) releaseMemberConns() {
	defer s.membershipDone.Done()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	replaced := false
	for {
		select {
		case <-s.membershipStop:
			return
		case <-ticker.C:
		}
		if len(s.nodeConns.names()) == 0 {
			replaced = false
			continue
		}
		owner := s.ordered.view().Roles["coordinator"].Owner
		before := replaced
		replaced = owner != "" && owner != s.ordered.id
		if before && replaced {
			s.nodeConns.closeIdle()
		}
	}
}

// dialAddress is the host and port a client dials for origin.
func dialAddress(origin string) *string {
	u, err := url.Parse(origin)
	if err != nil {
		return nil
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	address := net.JoinHostPort(u.Hostname(), port)
	return &address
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
