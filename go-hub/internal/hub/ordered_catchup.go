package hub

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	meshcore "github.com/megamen32/mesh-core/bindings/go"
)

// A node that comes back to the coordinator role takes newer rights straight
// from the voter that holds them. The usual way leads through the public entry,
// which stays closed until some coordinator is up to date.

// meshd refuses an answer over 1 MiB, and JSON carries bytes as base64.
const orderedRightsPart = 512 << 10

type orderedRightsRequest struct{ Offset int }

type orderedRightsReply struct {
	Digest string
	Size   int
	Data   []byte
}

// heldRights is what this node holds, exactly as its observation states it.
func (s *Server) heldRights() (controlSnapshot, bool) {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.authInitialized || s.authState.Pending || s.authState.Generation == 0 {
		return controlSnapshot{}, false
	}
	var bundle authSnapshot
	var err error
	if s.authState.ReadOnly {
		bundle, err = s.readAuthSlot(s.authState)
	} else {
		bundle, err = s.numberOwnRightsLocked()
	}
	if err != nil || authSnapshotDigest(bundle) != s.authState.Digest {
		return controlSnapshot{}, false
	}
	snapshot := controlSnapshot{Revision: bundle.Generation, Generation: bundle.Generation, Bundle: bundle,
		InstructionSets: s.sharedInstructionSets()}
	snapshot.SHA256 = controlSnapshotChecksum(snapshot)
	return snapshot, true
}

func (s *Server) sharedInstructionSets() *instructionSetsState {
	s.instructionSetsMu.RLock()
	defer s.instructionSetsMu.RUnlock()
	if len(s.instructionSets) == 0 {
		return nil
	}
	return &instructionSetsState{Sets: cloneInstructionSets(s.instructionSets)}
}

func (s *Server) answerOrderedRights(w io.Writer, peer string, request orderedRightsRequest) {
	if !s.ordered.currentPeer(context.Background(), peer) {
		return
	}
	snapshot, ok := s.heldRights()
	if !ok {
		return
	}
	raw := orderedJSON(snapshot)
	if request.Offset < 0 || request.Offset > len(raw) {
		return
	}
	part := raw[request.Offset:min(len(raw), request.Offset+orderedRightsPart)]
	_, _ = w.Write(orderedJSON(orderedRightsReply{Digest: authSnapshotDigest(snapshot.Bundle), Size: len(raw), Data: part}))
}

// catchUpFrom installs the rights that held describes.
func (s *Server) catchUpFrom(parent context.Context, held orderedObservation) error {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	var raw []byte
	for {
		answer, err := s.ordered.mesh.Send(ctx, meshcore.SendRequest{Peer: held.Node, Service: "gptadmin-control",
			TaskID: newRequestTraceID(), Body: map[string]any{"ordered-rights-v1": orderedRightsRequest{Offset: len(raw)}}})
		if err != nil {
			return err
		}
		var part orderedRightsReply
		if json.Unmarshal(answer, &part) != nil || part.Digest != held.Digest || part.Size > s.cfg.AuthSnapshotBudget+nodeControlEnvelopeHeadroom {
			return errors.New("the voter's rights changed meanwhile")
		}
		raw = append(raw, part.Data...)
		if len(raw) >= part.Size || len(part.Data) == 0 {
			break
		}
	}
	var snapshot controlSnapshot
	if json.Unmarshal(raw, &snapshot) != nil || !held.states(snapshot.Bundle) {
		return errors.New("the voter sent other rights than it stated")
	}
	s.applyControlSnapshot(ctx, snapshot, "voter "+held.Node, held)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.authState.Generation != held.Generation || s.authState.Digest != held.Digest {
		return errors.New("the voter's rights were not installed")
	}
	return nil
}

// newerVoter finds the voter with the newest rights when this node lacks them.
func (s *Server) newerVoter(parent context.Context) (orderedObservation, bool, error) {
	ctx, cancel := context.WithTimeout(parent, time.Second)
	defer cancel()
	local, reason := s.localAdmission(ctx)
	if reason != "" {
		return orderedObservation{}, false, errors.New(reason)
	}
	s.mu.Lock()
	replaceable := s.replacesOwnRightsLocked()
	s.mu.Unlock()
	group, _, _ := s.ordered.liveElection(ctx)
	newest, found := newestRights(local, s.rosterObservations(ctx, local, group), replaceable)
	return newest, found, nil
}

func newestRights(local orderedObservation, peers []orderedObservation, replaceable bool) (orderedObservation, bool) {
	newest, found := local, false
	for _, peer := range peers {
		other := replaceable && !found && peer.Generation == local.Generation && peer.Digest != local.Digest
		if peer.Node != "" && peer.Generation != 0 && (peer.Generation > newest.Generation || other) {
			newest, found = peer, true
		}
	}
	return newest, found
}
