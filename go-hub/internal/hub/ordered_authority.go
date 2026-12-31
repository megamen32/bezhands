package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"
)

var errRightsReplaced = errors.New("took newer rights from another voter, confirming them")

const (
	orderedAuthorityInterval = 500 * time.Millisecond
	orderedAuthorityRetry    = 100 * time.Millisecond
	orderedTakeoverStep      = 1000
	// Neighbours give a silent coordinator up only after a longer silence.
	orderedAuthorityGap = 5 * time.Second
)

// authorityRecheck is how old the majority's consent to a change may be when
// the change takes effect. A node takes several seconds to lose its role.
const authorityRecheck = time.Second

// authorityChange is what this node stood for before it began to write.
type authorityChange struct {
	held    *orderedObservation
	started time.Time
}

func (s *Server) startAuthorityChange(reader bool) authorityChange {
	change := authorityChange{started: time.Now()}
	if !reader && s.ordered != nil {
		change.held = s.admissionState.Load()
	}
	return change
}

// stillHeld asks the majority once more when a change took long to write.
// A stopped disk gives the role to another node, and what that node grants
// must not compete with what the former coordinator finishes later.
func (s *Server) stillHeld(change authorityChange) error {
	took := time.Since(change.started)
	if change.held == nil || took <= authorityRecheck {
		return nil
	}
	held := func() *orderedObservation { return change.held }
	if err := s.ordered.confirmWriteAs(context.Background(), "auth-still-held", held); err != nil {
		return fmt.Errorf("authority change took %s and was taken back: %w", took.Round(time.Second), err)
	}
	return nil
}

// writeHeldAuthority replaces one authority file, or puts previous back when
// this node lost its role meanwhile. The caller owns s.mu and the store lock.
func (s *Server) writeHeldAuthority(path string, next, previous any, limit int) error {
	change := s.startAuthorityChange(false)
	if err := writeAccessStateJSON(path, next, limit); err != nil {
		return err
	}
	if err := s.stillHeld(change); err != nil {
		return errors.Join(err, writeAccessStateJSON(path, previous, limit))
	}
	return nil
}

// finishAuthorityChangeLocked makes next the local authority, or restores
// previous when this node lost its role while it was writing.
func (s *Server) finishAuthorityChangeLocked(change authorityChange, previous, next authSnapshotState) error {
	if err := writeAccessStateJSON(s.authStatePath(), next, 4096); err != nil {
		return err
	}
	if err := s.stillHeld(change); err != nil {
		if restore := writeAccessStateJSON(s.authStatePath(), previous, 4096); restore != nil {
			return errors.Join(err, restore)
		}
		s.authState = previous
		s.publishAdmissionLocked()
		return err
	}
	s.authState = next
	return nil
}

// reconcileOrderedAuthority applies the signed coordinator decision to the
// local auth-continuity generation. The mesh view is the fencing decision, so
// a static reader configuration can safely become writable only while this
// node owns the coordinator role.
//
// The role alone is not enough. Another node may have led while this one was
// away, so a node that has just started, lost the role or lost sight of the
// majority reads like any other until a majority confirms that its rights are
// the latest. A node that was cut off never sees itself lose the role.
func (s *Server) reconcileOrderedAuthority() error {
	if s.ordered == nil || !s.authContinuityEnabled() {
		return nil
	}
	view := s.ordered.view()
	if s.ordered.mesh != nil && (s.ordered.doubted.Swap(false) || view.outnumbered() || s.outranked()) && !s.rightsUnconfirmed.Swap(true) {
		log.Printf("this node may have been replaced as coordinator, its rights need a new confirmation")
	}
	if owner := view.Roles["coordinator"].Owner; owner != s.ordered.id {
		s.connectionRights.delivery.reset()
		if owner != "" && s.ordered.mesh != nil {
			s.rightsUnconfirmed.Store(true)
		}
		return nil
	}
	s.mu.Lock()
	before, initialized := s.authState, s.authInitialized
	s.mu.Unlock()
	if !initialized || before.Pending || before.Generation == 0 {
		return errors.New("ordered auth continuity is not ready")
	}
	if !before.ReadOnly && !s.rightsUnconfirmed.Load() {
		return nil
	}
	if s.authLocalID == "" {
		return errors.New("ordered local auth identity is missing")
	}
	// Peers answer over the network: nobody waits for them on the state lock.
	if s.ordered.mesh != nil {
		if behind, err := s.catchUp(); err != nil {
			return err
		} else if behind {
			return errRightsReplaced
		}
	}
	if err := s.ordered.writable(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.authState != before {
		return errors.New("rights changed during confirmation")
	}
	if before.ReadOnly {
		if err := s.takeOverRightsLocked(); err != nil {
			return err
		}
	}
	s.rightsUnconfirmed.Store(false)
	s.publishAdmissionLocked()
	return nil
}

// outranked follows up a vote that one member refused while the others agreed.
// Only newer rights count: a member that refuses for its own reasons must not
// keep the coordinator from leading.
func (s *Server) outranked() bool {
	if !s.ordered.questioned.Swap(false) || s.rightsUnconfirmed.Load() {
		return false
	}
	_, newer, err := s.newerVoter(context.Background())
	return err == nil && newer
}

// catchUp reports whether this node was behind another voter, and installs that
// voter's rights if so.
func (s *Server) catchUp() (bool, error) {
	newest, found, err := s.newerVoter(context.Background())
	if err != nil || !found {
		return false, err
	}
	return true, s.catchUpFrom(context.Background(), newest)
}

// takeOverRightsLocked makes the rights received here the network's current
// ones, under the source id they came with.
func (s *Server) takeOverRightsLocked() error {
	s.connectionRights.delivery.reset()
	next := s.authState
	if next.ControlSource = s.networkSource(); next.ControlSource == "" {
		next.ControlSource = next.WriterID
	}
	next.WriterID, next.ReadOnly, next.TakenOver = s.authLocalID, false, true
	if err := writeAccessStateJSON(s.authStatePath(), next, 4096); err != nil {
		return err
	}
	s.authState = next
	s.controlSource.Store(&next.ControlSource)
	return nil
}

// ownGenerationLocked numbers a change made here. The first one after a
// takeover jumps: the former coordinator may have made a few that reached only
// some members, and those would refuse other rights under the same number. The
// clock keeps two takeovers from the same rights apart: the first of them may
// have jumped too, and this node need not know.
func (s *Server) ownGenerationLocked(next uint64) uint64 {
	if !s.authState.TakenOver {
		return next
	}
	return max(next, s.authState.Generation+orderedTakeoverStep, uint64(max(0, s.now().Unix())))
}

// confirmOwnRightsLocked spares a write that comes right after the start the
// wait for the next look. A majority has just agreed to it.
func (s *Server) confirmOwnRightsLocked() bool {
	if !s.orderedVoter() || !s.rightsUnconfirmed.Load() || !s.authInitialized || s.authState.Pending || s.authState.ReadOnly ||
		s.ordered.view().Roles["coordinator"].Owner != s.ordered.id {
		return false
	}
	// The state lock is held: only compare, never install.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	local, reason := s.localAdmission(ctx)
	group, _, _ := s.ordered.liveElection(ctx)
	if reason != "" {
		return false
	}
	if _, behind := newestRights(local, s.rosterObservations(ctx, local, group), true); behind {
		return false
	}
	s.rightsUnconfirmed.Store(false)
	s.publishAdmissionLocked()
	return true
}

// followOrderedAuthority repeats the check, quickly while this node holds the
// role and still has to confirm its rights: the entry waits for that.
func (s *Server) followOrderedAuthority(ctx context.Context) {
	retry, said, current, claimed := orderedAuthorityRetry, "", false, false
	for {
		pause := orderedAuthorityInterval
		err := s.reconcileOrderedAuthority()
		if owner := s.ordered.view().Roles["coordinator"].Owner; owner == "" || owner == s.ordered.id {
			current = false
			if !claimed && s.authContinuityEnabled() && s.effectiveAuthMode() == "writer" {
				// The membership loop started before the rights were confirmed.
				s.claimWriterMembership()
				claimed = true
			}
		} else if err == nil && !current && s.authContinuityEnabled() {
			// A follower that has just started need not wait for its heartbeat.
			var behind bool
			behind, err = s.catchUp()
			current = err == nil && !behind
		}
		if err != nil {
			pause = retry
			if err.Error() != coordinatorInTransition { // this Hub's own copy, no peer to spare
				retry = min(2*retry, 2*time.Second)
			}
			if err.Error() != said && err != errRightsReplaced {
				said = err.Error()
				log.Printf("rights are not confirmed yet: %s", said)
			}
		} else {
			retry, said = orderedAuthorityRetry, ""
		}
		looked := time.Now()
		select {
		case <-ctx.Done():
			return
		case <-s.taskRuntimeStop:
			return
		case <-time.After(pause):
		}
		if s.ordered.mesh != nil && time.Since(looked) > pause+orderedAuthorityGap {
			s.ordered.doubted.Store(true) // the whole machine stood still, its neighbours did not
		}
	}
}

// outnumbered: this node sees no majority, so the others may lead without it.
func (view meshRoleView) outnumbered() bool {
	dead := 0
	for _, raw := range view.Candidates {
		var member struct{ Status string }
		if json.Unmarshal(raw, &member) == nil && member.Status == "dead" {
			dead++
		}
	}
	return len(view.Candidates) >= 3 && 2*dead >= len(view.Candidates)
}
