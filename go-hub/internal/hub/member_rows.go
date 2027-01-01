package hub

import (
	"iter"
	"maps"
	"slices"
	"time"
)

// A Hub that led the network before it was enrolled, or without looking, wrote
// a row for itself under its executor's id. The row holds no credential and is
// a leftover once the same executor has an enrolled one: two owners of a name
// would close its queue. It stays on record, because members read the build of
// the network's first coordinator from there.
func leftoverSelfRow(row *nodeMember, rows iter.Seq[*nodeMember]) bool {
	if row.KeyHash != "" || row.LocalID != "" && row.LocalID != row.NodeID {
		return false
	}
	for other := range rows {
		if other != nil && other.NodeID != row.NodeID && other.Name == row.Name && other.State != nodeStateDisabled &&
			other.LocalID == row.NodeID && (row.LocalFingerprint == "" || row.LocalFingerprint == other.LocalFingerprint) {
			return true
		}
	}
	return false
}

// retiredMembershipRow is an old enrollment of a name that a non-disabled
// member still holds with its key. It stays on record; the machine panel must
// not show the same machine twice.
func retiredMembershipRow(row *nodeMember, rows iter.Seq[*nodeMember]) bool {
	if row == nil || row.State != nodeStateDisabled {
		return false
	}
	for other := range rows {
		if other != nil && other != row && other.Name == row.Name && other.State != nodeStateDisabled && other.KeyHash != "" {
			return true
		}
	}
	return false
}

// withoutLeftovers is what every lookup by name goes through.
func withoutLeftovers(rows []*nodeMember) []*nodeMember {
	return slices.DeleteFunc(slices.Clone(rows), func(row *nodeMember) bool {
		return row != nil && leftoverSelfRow(row, slices.Values(rows))
	})
}

// enrolledSelfRowLocked is the row this Hub got when it joined the network.
// Callers hold membershipMu.
func (s *Server) enrolledSelfRowLocked(identity string) *nodeMember {
	if row := s.membership.Nodes[identity]; identity != "" && row != nil && row.State != nodeStateDisabled {
		return row
	}
	return nil
}

func (s *Server) selfNodeID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.selfNodeIDLocked()
}

// leadUnderEnrolledRow keeps that row alive while this Hub leads and sends no
// heartbeat to anyone. It reports whether the row changed.
func leadUnderEnrolledRow(row *nodeMember, now time.Time) bool {
	if row == nil || row.State == nodeStateReady && row.LeaseExpires.Sub(now) >= nodeLeaseTTL/2 {
		return false
	}
	if row.State == nodeStateOffline {
		row.State = nodeStateReady
	}
	row.LastSeen, row.LeaseExpires = now, now.Add(nodeLeaseTTL)
	return true
}

func memberRows(nodes map[string]*nodeMember) []*nodeMember {
	return slices.Collect(maps.Values(nodes))
}
