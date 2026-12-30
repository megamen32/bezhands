package hub

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"
)

func unavailableExecutorQueue(detail string) map[string]any {
	return map[string]any{"status": "failed", "error": map[string]any{"code": "executor_queue_unavailable", "message": detail}, "executed": false, "retryable": true}
}

type executorEnrollment struct {
	nodeMember
	voter bool
}

func (e *executorEnrollment) bound() bool {
	return e.LocalID != "" && e.LocalFingerprint != ""
}

func (e *executorEnrollment) matches(id, fingerprint string) bool {
	return id != "" && fingerprint != "" && (e.LocalID == "" || e.LocalID == id) &&
		(e.LocalFingerprint == "" || e.LocalFingerprint == fingerprint)
}

func conflictingExecutorPin(stored any, enrolled string) bool {
	return enrolled != "" && stored != nil && stored != "" && stored != enrolled
}

var errExecutorConflict = errors.New("conflicting executor ownership")
var errExecutorUnavailable = errors.New("executor is not available for new work")

// The caller holds s.mu. Resolve once by enrolled principal for both dispatch
// and queue credentials. A copy keeps subsequent heartbeats outside this read.
func (s *Server) executorEnrollmentLocked(target string) (*executorEnrollment, error) {
	s.membershipMu.Lock()
	defer s.membershipMu.Unlock()
	return s.executorEnrollmentBothLocked(target)
}

// The caller holds both s.mu and s.membershipMu, in that order.
func (s *Server) executorEnrollmentBothLocked(target string) (*executorEnrollment, error) {
	var members map[string]*nodeMember
	memberView := false
	if s.membership != nil {
		members = s.membership.Nodes
	} else if s.membershipView != nil {
		memberView = true
		members = make(map[string]*nodeMember, len(s.membershipView.Nodes))
		for _, member := range s.membershipView.Nodes {
			if member != nil {
				members[member.NodeID] = member
			}
		}
	}
	if members == nil {
		return nil, nil
	}
	var voter, ordinary *nodeMember
	var named, disabledVoter bool
	for id, m := range members {
		if m == nil || m.Name != target || leftoverSelfRow(m, maps.Values(members)) {
			continue
		}
		named = true
		if id == "" || m.NodeID != id {
			return nil, errExecutorConflict
		}
		var isVoter bool
		if s.peerTLS != nil {
			_, isVoter = s.peerTLS.peers[id]
		}
		if m.State == nodeStateDisabled {
			disabledVoter = disabledVoter || isVoter
			continue
		}
		if !containsString(m.Capabilities, "executor") || (m.State != nodeStateReady && m.State != nodeStateOffline && m.State != nodeStateDraining) {
			return nil, errExecutorUnavailable
		}
		if isVoter {
			peer := s.peerTLS.peers[id]
			if voter != nil || (m.KeyHash != "" && !strings.EqualFold(peer.NodeKeyHash, m.KeyHash)) {
				return nil, errExecutorConflict
			}
			voter = m
		} else {
			if ordinary != nil {
				return nil, errExecutorConflict
			}
			ordinary = m
		}
	}
	owner := ordinary
	if voter != nil {
		// The old writer also enrolled its own executor under its server UUID.
		// Only that exact row can be an alias. Its credential never owns the queue.
		if ordinary != nil && (voter.KeyHash == "" || voter.LocalFingerprint == "" || ordinary.NodeID != voter.LocalID || ordinary.LocalID != voter.LocalID ||
			ordinary.LocalFingerprint != voter.LocalFingerprint || ordinary.State == nodeStateDraining) {
			return nil, errExecutorConflict
		}
		owner = voter
	} else if disabledVoter || (named && owner == nil) {
		return nil, errExecutorUnavailable
	}
	if owner == nil {
		return nil, nil
	}
	selected := &executorEnrollment{nodeMember: *owner, voter: voter != nil}
	if pin := s.localExecutors[target]; pin != nil {
		id, fp := pin["server_id"], pin["fingerprint"]
		if pin["public_key"] == "" || !selected.matches(id, fp) ||
			owner.NodeID != s.selfNodeIDLocked() && !localExecutorSharesQueue(s.localExecutorAuthorityID(), owner.NodeID, id, selected.voter) {
			return nil, errExecutorConflict
		}
		// The original writer can have only its auto-created server UUID row.
		selected.LocalID, selected.LocalFingerprint = id, fp
	}
	if agent := s.agents[target]; agent != nil {
		if agent.Status == "disabled" {
			return nil, errExecutorUnavailable
		}
		id, fp := firstString(agent.Meta, "server_id"), firstString(agent.Meta, "fingerprint")
		if conflictingExecutorPin(agent.Meta["server_id"], selected.LocalID) || conflictingExecutorPin(agent.Meta["fingerprint"], selected.LocalFingerprint) {
			return nil, errExecutorConflict
		}
		// An original writer can be seen remotely after an election. Its
		// auto-created row uses the executor UUID itself as the node ID.
		if selected.voter && selected.NodeID == id && !selected.bound() && truthyAny(agent.Meta["approved"]) && selected.matches(id, fp) {
			selected.LocalID, selected.LocalFingerprint = id, fp
		}
		if selected.bound() {
			if approved, set := agent.Meta["approved"]; agent.Status == "awaiting_approval" || (set && !truthyAny(approved)) {
				return nil, errExecutorUnavailable
			}
		}
	}
	if selected.voter && (!selected.bound() || (!memberView && selected.KeyHash == "" && selected.NodeID != selected.LocalID)) {
		return nil, errExecutorConflict
	}
	return selected, nil
}

const executorHeartbeatMaxBytes = 64 << 10

// executorTarget names the executor that a queue or heartbeat request is for.
func executorTarget(r *http.Request) (string, error) {
	var name string
	switch {
	case strings.HasPrefix(r.URL.Path, "/queue/"):
		parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/queue/"), "/"), "/")
		if len(parts) == 0 || len(parts) > 2 {
			return "", nil
		}
		if !(len(parts) == 1 && r.Method == http.MethodGet || len(parts) == 2 && r.Method == http.MethodGet && parts[1] == "durable-capability" || len(parts) == 2 && r.Method == http.MethodPost && (parts[1] == "history" || parts[1] == "result" || parts[1] == "progress" || parts[1] == "accept" || parts[1] == "reject" || parts[1] == "acl-check" || parts[1] == "child-task-resume")) {
			return "", nil
		}
		var err error
		name, err = url.PathUnescape(parts[0])
		if err != nil {
			return "", errors.New("invalid executor queue name")
		}
	case r.URL.Path == "/heartbeat" && r.Method == http.MethodPost:
		if r.Body == nil || r.Body == http.NoBody {
			return "", errors.New("missing executor heartbeat")
		}
		data, err := io.ReadAll(io.LimitReader(r.Body, executorHeartbeatMaxBytes+1))
		if err != nil || len(data) > executorHeartbeatMaxBytes {
			return "", errors.New("invalid executor heartbeat")
		}
		_ = r.Body.Close()
		r.Body = io.NopCloser(bytes.NewReader(data))
		var beat map[string]any
		if json.Unmarshal(data, &beat) != nil {
			return "", errors.New("invalid executor heartbeat")
		}
		name = firstString(beat, "name", "server_name", "host", "hostname")
	default:
		return "", nil
	}
	name = canonicalShellQueueName(name)
	if name == "" || strings.ContainsAny(name, "/\\") {
		return "", errors.New("invalid executor name")
	}
	return "shell:" + name, nil
}
