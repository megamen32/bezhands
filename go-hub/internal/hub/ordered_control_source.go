package hub

import (
	"context"
	"encoding/json"
	"log"

	meshcore "github.com/megamen32/mesh-core/bindings/go"
)

// A network has one control source id, whoever leads it. Its members remember
// the id at enrollment and refuse any other, so a new coordinator goes on
// announcing the id it received together with the rights. Only a coordinator
// confirmed by the signed roster ever announces rights, see
// reconcileOrderedAuthority.

// networkSource is that id, empty while this node has received or made none.
func (s *Server) networkSource() string {
	if id := s.controlSource.Load(); id != nil {
		return *id
	}
	return ""
}

// machineNetwork scopes the computer numbers that the panel groups machines by.
// The first coordinator of a network records the id only at its next start, but
// leads under its own id until then, which is the one it will record. A Hub
// without a network is a network of its own.
func (s *Server) machineNetwork() string {
	if id := s.networkSource(); id != "" {
		return id
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case !s.authContinuityEnabled() && s.nodeIdentity == nil && s.ordered == nil:
		return s.localReadbackOwnerIDLocked()
	case s.authState.Generation != 0 && !s.authState.ReadOnly && s.authState.WriterID == s.authLocalID:
		return s.authLocalID
	}
	return ""
}

// authSource is whose snapshots this node takes. A member keeps the enrolled
// id for good; a voter follows the elected coordinator.
func (s *Server) authSource() string {
	if id := s.followedSource.Load(); id != nil {
		return *id
	}
	return s.cfg.AuthSourceID
}

// recordedNetworkSource reads the id out of the state a node starts with. A
// state of the previous version does not name it, but holds it: a reader keeps
// the announced id, the first coordinator its own. pin is that version's
// setting for a coordinator which had already changed.
func recordedNetworkSource(state authSnapshotState, pin string) string {
	switch {
	case state.Generation == 0:
		return ""
	case state.ControlSource != "":
		return state.ControlSource
	case !state.ReadOnly && pin != "":
		return pin
	}
	return state.WriterID
}

// adoptRecordedSource makes a voter go by the rights it holds. Its settings
// and enrollment may still name a coordinator from before the ordered mode.
func (s *Server) adoptRecordedSource() {
	s.mu.Lock()
	defer s.mu.Unlock()
	// REMOVE_AFTER(1279): from then on every state names the id itself.
	pin := s.cfg.LegacyMemberControlSource
	id := recordedNetworkSource(s.authState, pin)
	if id == "" {
		return
	}
	s.controlSource.Store(&id)
	s.authState.ControlSource = id
	if s.authState.ReadOnly {
		s.followSourceLocked(s.authState.WriterID)
	} else {
		s.followSourceLocked(id)
	}
}

func (s *Server) followSourceLocked(id string) {
	if id == "" {
		return
	}
	s.followedSource.Store(&id)
	if s.nodeIdentity == nil || s.nodeIdentity.WriterID == id {
		return
	}
	s.nodeIdentity.WriterID = id
	if err := saveNodeIdentityFile(s.nodeIdentityPath(), *s.nodeIdentity); err != nil {
		log.Printf("node identity writer update failed: %v", err)
	}
}

func (s *Server) orderedVoter() bool { return s.ordered != nil && s.ordered.mesh != nil }

// coordinatorHolds asks the elected coordinator over the signed mesh whether
// these are its rights. The digest covers the source id, so a voter needs no
// earlier agreement on that id, and a foreign Hub cannot pass.
func (s *Server) coordinatorHolds(parent context.Context, bundle authSnapshot) (orderedObservation, bool) {
	ctx, cancel := context.WithTimeout(parent, orderedWitnessTimeout)
	defer cancel()
	_, coordinator, reason := s.ordered.liveElection(ctx)
	if reason != "" || coordinator == "" || coordinator == s.ordered.id {
		return orderedObservation{}, false
	}
	held := s.askPeerObservation(ctx, coordinator, false)
	return held, held.Writable && held.Writer == coordinator && held.states(bundle)
}

// states: a voter said over the signed mesh that it holds exactly these rights.
func (o orderedObservation) states(bundle authSnapshot) bool {
	return o.Node != "" && o.Generation != 0 && o.Generation == bundle.Generation && o.Digest == authSnapshotDigest(bundle)
}

// askPeerObservation returns what one roster member states about its rights,
// or nothing when it does not answer.
func (s *Server) askPeerObservation(ctx context.Context, peer string, again bool) orderedObservation {
	if !s.ordered.rosterPeer(peer) {
		return orderedObservation{}
	}
	ask := func() ([]byte, error) {
		return s.ordered.mesh.Send(ctx, meshcore.SendRequest{Peer: peer, Service: "gptadmin-control",
			TaskID: newRequestTraceID(), Body: "ordered-admission-v1"})
	}
	raw, err := ask()
	if err != nil && again && ctx.Err() == nil && s.ordered.rosterPeer(peer) {
		raw, err = ask()
	}
	var remote orderedObservation
	if err != nil || json.Unmarshal(raw, &remote) != nil || remote.Node != peer {
		return orderedObservation{}
	}
	return remote
}

// takesControlSource decides whether a snapshot under this source id may
// replace the rights held here.
func (s *Server) takesControlSource(ctx context.Context, bundle authSnapshot, held orderedObservation) bool {
	s.mu.Lock()
	enrolled := ""
	if s.nodeIdentity != nil {
		enrolled = s.nodeIdentity.WriterID
	}
	s.mu.Unlock()
	source := s.authSource()
	if bundle.WriterID == "" {
		return false
	}
	known := (enrolled == "" || enrolled == bundle.WriterID) && (source == "" || source == bundle.WriterID)
	if !s.orderedVoter() {
		return known
	}
	proven := held.states(bundle)
	if known && !proven && s.networkSource() != "" {
		return true
	}
	if !proven {
		held, proven = s.coordinatorHolds(ctx, bundle)
	}
	if !known && !proven {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// A coordinator of the previous version does not state the network's id:
	// the one announced may be only its own, so the id recorded here stays.
	id := held.ControlSource
	if id == "" && s.networkSource() == "" {
		id = bundle.WriterID
	}
	if id != "" {
		s.controlSource.Store(&id)
	}
	s.followSourceLocked(bundle.WriterID)
	return true
}

// replacesOwnRightsLocked: this node led, went away and wrote something nobody
// took over, while its successor wrote the same generation. The rights in use
// are the successor's.
func (s *Server) replacesOwnRightsLocked() bool {
	return !s.authState.ReadOnly && s.orderedVoter() && s.rightsUnconfirmed.Load()
}
