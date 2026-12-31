package hub

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/megamen32/gptadmin/go-hub/internal/hub/controlstore"
	meshcore "github.com/megamen32/mesh-core/bindings/go"
)

func (r verifiedRoster) renewalDue(self string, now int64) bool {
	if r.state(self, now).Limited {
		return false
	}
	window := min(uint64(r.Expires-r.Issued), r.MaxStaleness)
	return uint64(now-r.Issued) >= max(1, window/2)
}

// Use the verified payload, not MeshD's runtime projection or the bootstrap
// members file. The CLI's publish command rebuilds roles and priorities.
func nextRosterPayload(r verifiedRoster, now int64, nodeID, name, role string) ([]byte, error) {
	ttl := r.Expires - r.Issued
	if r.Serial == 0 || r.Serial == math.MaxUint64 || now < r.Issued || now > math.MaxInt64-ttl {
		return nil, errors.New("cannot advance roster serial or validity")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(r.payload, &fields); err != nil {
		return nil, err
	}
	fields["serial"] = orderedJSON(r.Serial + 1)
	fields["issued_at"] = orderedJSON(now)
	fields["expires_at"] = orderedJSON(now + ttl)
	if nodeID != "" {
		if role != "candidate" && role != "leaf" && role != standbyRole {
			return nil, errors.New("ordered_role must be candidate, leaf or standby")
		}
		if name == "" || r.nodes[nodeID].ID != "" || slices.Contains(r.Revoked, nodeID) {
			return nil, errors.New("invalid, existing or revoked ordered node")
		}
		var priority uint64
		for _, raw := range r.Nodes {
			var row struct {
				Priority uint32 `json:"priority"`
			}
			if err := json.Unmarshal(raw, &row); err != nil {
				return nil, err
			}
			priority = max(priority, uint64(row.Priority)+1)
		}
		node := orderedJSON(map[string]any{"name": name, "node_id": nodeID, "priority": priority, "roles": []string{role}})
		fields["nodes"] = orderedJSON(append(slices.Clone(r.Nodes), node))
	}
	return json.Marshal(fields)
}

func (f rosterFiles) signingKey(r verifiedRoster) string {
	name := "domain.key"
	if r.Successor != "" {
		name = "successor.key"
	}
	return filepath.Join(filepath.Dir(f.Path), name)
}

var errRoleSupport = errors.New("cannot add leaf: update all candidates to 1279 or later and ensure they are online and confirm roster role support")

func (o *orderedControl) requireRoleSupport(parent context.Context, base verifiedRoster) error {
	ctx, cancel := context.WithTimeout(parent, orderedIngressBudget)
	defer cancel()
	for peer := range base.members {
		if peer == o.id {
			continue
		}
		if o.mesh == nil {
			return errRoleSupport
		}
		reply, err := o.sendMesh(ctx, peer, "ordered-roles-v1")
		var ack struct {
			Roles  bool
			Serial uint64
			Node   string
		}
		if err != nil || json.Unmarshal(reply, &ack) != nil || !ack.Roles || ack.Serial != base.Serial || ack.Node != peer {
			return errRoleSupport
		}
	}
	return nil
}

func (o *orderedControl) publishRoster(ctx context.Context, base verifiedRoster, nodeID, name, role string) (verifiedRoster, error) {
	now := time.Now().Unix()
	if base.state(o.id, now).Limited || (nodeID == "" && !base.renewalDue(o.id, now)) {
		return verifiedRoster{}, controlstore.ErrRosterLimited
	}
	if o.sequencePromotion != nil {
		if err := o.sequencePromotion(); err != nil {
			return verifiedRoster{}, err
		}
	}
	payload, err := nextRosterPayload(base, now, nodeID, name, role)
	if err != nil {
		return verifiedRoster{}, err
	}
	// Never hold the file or snapshot locks while confirming: witnesses and
	// liveElection both read the current roster. Fence that vote below.
	if nodeID != "" {
		if role == "leaf" || role == standbyRole {
			if err := o.requireRoleSupport(ctx, base); err != nil {
				return verifiedRoster{}, err
			}
		}
		err = o.confirmImage(rosterPullKey, json.RawMessage(payload))
	} else if len(base.members) >= 3 {
		if o.mesh == nil {
			return verifiedRoster{}, errors.New("roster renewal needs majority transport")
		}
		err = o.confirmRenewal(ctx, base, now, payload)
	}
	if err != nil {
		return verifiedRoster{}, err
	}
	return o.signRoster(ctx, base, payload)
}

// signRoster signs a payload the members confirmed and installs it, unless the
// roster on disk is not base any more.
func (o *orderedControl) signRoster(ctx context.Context, base verifiedRoster, payload []byte) (verifiedRoster, error) {
	f := o.rosterFiles
	orderedRosterMu.Lock()
	defer orderedRosterMu.Unlock()
	var next verifiedRoster
	err := withStateFileLock(f.Path, func() error {
		data, err := os.ReadFile(f.Path)
		if err != nil {
			return err
		}
		current, err := f.acceptLocked(ctx, data, false, "")
		if err != nil {
			return err
		}
		if !bytes.Equal(current.payload, base.payload) || current.state(o.id, time.Now().Unix()).Limited {
			return errors.New("roster changed or expired before signing")
		}
		signed, err := f.run(ctx, payload, "sign", "--key", f.signingKey(current))
		if err != nil {
			return err
		}
		if ctx.Err() != nil || current.state(o.id, time.Now().Unix()).Limited {
			return controlstore.ErrRosterLimited
		}
		next, err = f.acceptLocked(ctx, signed, true, o.id)
		return err
	})
	return next, err
}

// Election can move without moving the domain key. Only ask the elected
// writer to witness a deterministic timestamp advance, never to sign or
// accept an arbitrary roster. Admission changes stay on the writer path.
type renewalProposal struct {
	Serial uint64            `json:"serial"`
	Issued int64             `json:"issued_at"`
	Digest [sha256.Size]byte `json:"digest"`
}

func (o *orderedControl) confirmRenewal(ctx context.Context, base verifiedRoster, now int64, payload []byte) error {
	group, writer, reason := o.liveElection(ctx)
	if reason != "" || group.serial != base.Serial {
		return errors.New("roster renewal needs a current coordinator")
	}
	if writer == o.id {
		return o.confirmImage(rosterPullKey, json.RawMessage(payload))
	}
	proposal := renewalProposal{base.Serial, now, sha256.Sum256(payload)}
	reply, err := o.mesh.Send(ctx, meshcore.SendRequest{Peer: writer, Service: "gptadmin-control", TaskID: newRequestTraceID(), Body: map[string]renewalProposal{"ordered-renew-v2": proposal}})
	var ack renewalProposal
	if err != nil || json.Unmarshal(reply, &ack) != nil || ack != proposal {
		return errors.New("roster renewal not confirmed by coordinator")
	}
	current, owner, reason := o.liveElection(ctx)
	if reason != "" || owner != writer || current.fingerprint != group.fingerprint {
		return errors.New("coordinator changed during roster renewal")
	}
	return nil
}

func (o *orderedControl) witnessRenewal(peer string, proposal renewalProposal) bool {
	if o.signedRoster == nil || peer == o.id || !o.currentPeer(context.Background(), peer) {
		return false
	}
	r, err := o.signedRoster()
	now := time.Now().Unix()
	if err != nil || len(r.members) < 3 || r.Serial != proposal.Serial || proposal.Issued > now || !r.renewalDue(o.id, proposal.Issued) {
		return false
	}
	payload, err := nextRosterPayload(r, proposal.Issued, "", "", "")
	return err == nil && sha256.Sum256(payload) == proposal.Digest && o.confirmImage(rosterPullKey, json.RawMessage(payload)) == nil
}

func (s *Server) maintainOrderedRoster(ctx context.Context) {
	o := s.ordered
	if o.mesh != nil {
		go s.followRosterMesh(ctx)
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var lastError, lastWayBack string
	var back wayBack
	for {
		r, err := o.signedRoster()
		if err == nil && r.renewalDue(o.id, time.Now().Unix()) {
			if _, err = os.Stat(o.rosterFiles.signingKey(r)); err == nil {
				attempt, cancel := context.WithTimeout(ctx, 2*orderedIngressBudget)
				_, err = o.publishRoster(attempt, r, "", "", "")
				cancel()
			} else if errors.Is(err, os.ErrNotExist) {
				err = nil // A reader never generates a new key.
			}
		}
		if err == nil {
			lastError = ""
		} else if lastError != err.Error() {
			lastError = err.Error()
			log.Printf("ordered roster renewal: %v", err)
		}
		if err == nil && len(r.members) > 1 {
			attempt, cancel := context.WithTimeout(ctx, 2*orderedIngressBudget)
			returning := back.run(s, attempt, r)
			cancel()
			if returning != nil && returning.Error() != lastWayBack {
				lastWayBack = returning.Error()
				log.Printf("ordered roster way back: %v", returning)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-s.taskRuntimeStop:
			return
		case <-ticker.C:
		}
	}
}

// manualLeaderShared counts the roster members that state holding exactly the
// rights of this node. This node counts when it may write them.
func (s *Server) manualLeaderShared(ctx context.Context, current verifiedRoster) (int, error) {
	stated := func() (orderedObservation, error) {
		local, reason := s.localAdmission(ctx)
		if !local.Writable {
			if reason == "" {
				reason = "нет большинства кандидатов на связи"
			}
			return local, fmt.Errorf("права этого узла не подтверждены: %s", reason)
		}
		return local, nil
	}
	local, err := stated()
	if err != nil {
		return 0, err
	}
	// A right written as the only candidate gets its generation when someone
	// asks for it. The saved candidates left with the rights before it: number
	// it now, so they count once they state this one and not that one.
	if _, err = s.reviseWriterControlBundle(); err != nil {
		return 0, fmt.Errorf("права этого узла не подтверждены: %v", err)
	}
	if local, err = stated(); err != nil {
		return 0, err
	}
	group, _, _ := s.ordered.liveElection(ctx)
	ask, cancel := context.WithTimeout(ctx, orderedWitnessTimeout)
	defer cancel()
	replies := make(chan bool, len(group.ids))
	peers := 0
	for _, peer := range group.ids {
		if peer == local.Node || group.dead[peer] || !current.members[peer] {
			continue
		}
		peers++
		go func() {
			remote := s.askPeerObservation(ask, peer, false)
			replies <- remote.Node == peer && remote.Generation == local.Generation && remote.Digest == local.Digest
		}()
	}
	held := 1
	for ; peers > 0; peers-- {
		select {
		case holds := <-replies:
			if holds {
				held++
			}
		case <-ask.Done():
			return held, ask.Err()
		}
	}
	return held, nil
}

// wayBack is the node's part of the way back, run every second while a saved
// order lies beside the roster. --restore made the saved candidates vote again
// under this node, so they receive the rights changed here; once a majority
// holds them, the saved order returns under the next serial. The old leader
// then finds these rights at the majority, whatever it asks first.
type wayBack struct {
	seen  os.FileInfo
	saved verifiedRoster
}

func (w *wayBack) run(s *Server, ctx context.Context, current verifiedRoster) error {
	o := s.ordered
	savedPath := o.rosterFiles.Path + manualLeaderSaved
	info, err := os.Stat(savedPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	// The file never changes while it exists, so the verifier runs once per file.
	if !sameRosterFile(w.seen, info) {
		saved, _, err := readManualRoster(ctx, o.rosterFiles, savedPath)
		if err != nil {
			return fmt.Errorf("сохранённый порядок не читается (%s): %w", savedPath, err)
		}
		w.seen, w.saved = info, saved
	}
	saved := w.saved
	if !manualLeaderBack(current, saved) {
		if !manualLeaderReturning(current, saved) {
			return nil // the takeover order still stands: --restore did not run
		}
		held, err := s.manualLeaderShared(ctx, current)
		if err != nil || held <= len(current.members)/2 {
			return err
		}
		payload, err := reissueRoster(current, current.Serial+1, restoreRows(current, saved), time.Now().Unix())
		if err != nil {
			return err
		}
		if err := o.confirmImage(rosterPullKey, json.RawMessage(payload)); err != nil {
			return err
		}
		if _, err := o.signRoster(ctx, current, payload); err != nil {
			return err
		}
		log.Printf("manual leader: прежний порядок возвращён, serial %d; ключ подписи %s больше не нужен на этой машине, если он живёт на другом сервере",
			current.Serial+1, o.rosterFiles.signingKey(current))
	}
	if err := os.Remove(savedPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
