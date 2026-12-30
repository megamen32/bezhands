package hub

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/megamen32/gptadmin/go-shellmcp/connectionrights"
)

const standbyWarning = "Отозвано. Запасной узел ещё не знает об отзыве"
const standbyPrompt = "pull-connection-rights-v1"

func (n rosterNode) standby() bool { return slices.Contains(n.Roles, standbyRole) }

func (s *Server) deliveryRoster() (verifiedRoster, bool) {
	if s.ordered == nil || s.ordered.signedRoster == nil {
		return verifiedRoster{}, false
	}
	r, err := s.ordered.signedRoster()
	return r, err == nil && r.fresh(s.now().Unix())
}

// localStandby holds also after the signed list expired: a standby keeps
// serving from the last one while home is lost. Every request asks, so it does
// not wait for the list's lock: a slow disk may hold that during a renewal.
func (s *Server) localStandby() bool {
	if s.ordered == nil || s.ordered.signedRoster == nil {
		return false
	}
	if self := s.ordered.self.Load(); self != nil {
		return self.standby()
	}
	r, err := s.ordered.signedRoster()
	return err == nil && r.nodes[s.ordered.id].standby()
}

// rightsPeer names the roster entry of a member and tells whether it is a
// standby and whether it may read the signed rights.
func (s *Server) rightsPeer(member *nodeMember) (string, bool, bool) {
	id := member.OrderedNodeID
	if id == "" {
		return s.legacyRightsPeer(member)
	}
	if s.ordered == nil || s.ordered.signedRoster == nil {
		return id, false, member.OrderedRole != standbyRole
	}
	r, ok := s.deliveryRoster()
	node := r.nodes[id]
	return id, node.standby(), ok && member.State != nodeStateDisabled && (node.standby() || node.candidate() && member.OrderedRole != standbyRole)
}

// legacyRightsPeer serves members enrolled before 1279. They never stored the
// roster key, and their node_id is not one, so the roster cannot place them:
// they stay ordinary nodes, as before. A standby always enrolls with a roster
// key, so a standby record without one is refused, and a node_id the roster
// does list as standby is treated as that standby.
func (s *Server) legacyRightsPeer(member *nodeMember) (string, bool, bool) {
	if member.OrderedRole == standbyRole {
		return member.NodeID, false, false
	}
	if r, ok := s.deliveryRoster(); ok && r.nodes[member.NodeID].standby() {
		return member.NodeID, true, member.State != nodeStateDisabled
	}
	return member.NodeID, false, member.State != nodeStateDisabled
}

// A revision is an opaque hash. Remember the last offer covering all pending
// revocations, even if unrelated grants have already changed on the writer.
type standbyReceipt struct {
	offered, confirmed string
	sending            bool
}
type standbyDelivery struct {
	mu        sync.Mutex
	peers     map[string]standbyReceipt
	preparing int
	pulling   sync.Mutex
	cleaned   bool
}

func (d *standbyDelivery) reset() {
	d.mu.Lock()
	d.peers = nil
	d.mu.Unlock()
}

func (s *Server) noteStandbyChanges(before, after connectionRecords) {
	if !s.standbyListed() {
		return
	}
	for subject, record := range after {
		if connectionrights.Revoked(record) && record.Record.Version != before[subject].Record.Version {
			d := &s.connectionRights.delivery
			d.mu.Lock()
			for id, p := range d.peers {
				d.peers[id] = standbyReceipt{sending: p.sending}
			}
			d.mu.Unlock()
			go s.promptStandbys()
			return
		}
	}
}

func (s *Server) offerStandby(id, known string) connectionRightsBundle {
	c := &s.connectionRights
	c.refresh.Lock()
	defer c.refresh.Unlock()
	bundle, _ := c.current()
	s.mu.Lock()
	bundle.Profiles = cloneAccessProfiles(s.accessProfiles)
	for id, profile := range bundle.Profiles {
		// Only home can check the owner behind a read of every file.
		profile.InspectAllFiles = false
		bundle.Profiles[id] = profile
	}
	bundle.Bindings = make(map[string]standbyBinding)
	bundle.Apps = make(map[string]standbyApp)
	for id, token := range s.managedMCP {
		if token.TokenKind == "oauth_refresh" {
			if app, ok := standbyApplication(id, token, s.oauthClients, bundle.Profiles); ok {
				bundle.Apps[id] = app
			}
			continue
		}
		profileID := token.ProfileID
		if profileID == "" {
			profileID = s.oauthClients[token.ClientID].ProfileID
		}
		if profileID == "" {
			profileID = standbyOwnerProfile(bundle.Profiles)
		}
		if profileID != "" && token.RevokedAt == 0 {
			bundle.Bindings[id] = standbyBinding{profileID, token.Scope, token.AccessMode}
		}
	}
	s.mu.Unlock()
	// Only the public decisions, profile restrictions and the approved machines
	// cross this boundary. The distinct hash forces a first download after
	// switching roles.
	bundle.Machines = s.signedMachines(bundle.Key)
	raw, _ := json.Marshal(bundle)
	bundle.Revision = sha256Hex(raw)
	d := &c.delivery
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.peers == nil {
		d.peers = map[string]standbyReceipt{}
	}
	receipt := d.peers[id]
	if known == receipt.offered || known == bundle.Revision || known == receipt.confirmed {
		receipt.confirmed = known
	} else {
		receipt.confirmed = ""
	}
	receipt.offered = bundle.Revision
	d.peers[id] = receipt
	return bundle
}

func (s *Server) standbyNotice() string {
	if !s.standbyListed() {
		return ""
	}
	r, ok := s.deliveryRoster()
	if !ok {
		return standbyWarning
	}
	d := &s.connectionRights.delivery
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.preparing > 0 {
		return standbyWarning
	}
	if len(s.connectionRights.revocations()) == 0 {
		return ""
	}
	for id, n := range r.nodes {
		if n.standby() && d.peers[id].confirmed == "" {
			return standbyWarning
		}
	}
	return ""
}

func (s *Server) revokeReply(reply map[string]any) map[string]any {
	if s.standbyListed() {
		reply["standby_warning"] = standbyWarning
		d := &s.connectionRights.delivery
		d.mu.Lock()
		d.preparing++
		d.mu.Unlock()
		go func() {
			s.updateConnectionRights()
			d.mu.Lock()
			d.preparing--
			d.mu.Unlock()
		}()
	}
	return reply
}

func (s *Server) promptStandbys() {
	r, ok := s.deliveryRoster()
	if !ok || s.ordered.mesh == nil || len(s.connectionRights.revocations()) == 0 || !s.signsConnectionRights() {
		return
	}
	d := &s.connectionRights.delivery
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.peers == nil {
		d.peers = map[string]standbyReceipt{}
	}
	for id, node := range r.nodes {
		p := d.peers[id]
		if !node.standby() || p.confirmed != "" || p.sending {
			continue
		}
		p.sending = true
		d.peers[id] = p
		go s.promptStandby(id)
	}
}

func (s *Server) promptStandby(id string) {
	d := &s.connectionRights.delivery
	defer func() {
		d.mu.Lock()
		p := d.peers[id]
		p.sending = false
		if d.peers != nil {
			d.peers[id] = p
		}
		d.mu.Unlock()
	}()
	for {
		r, ok := s.deliveryRoster()
		if !ok || !r.nodes[id].standby() || !s.signsConnectionRights() {
			return
		}
		d.mu.Lock()
		done := d.peers[id].confirmed != ""
		d.mu.Unlock()
		if done || len(s.connectionRights.revocations()) == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		reply, err := s.ordered.sendMesh(ctx, id, standbyPrompt)
		cancel()
		if err != nil || string(reply) != "true" {
			return // Offline: ordinary maintenance retries.
		}
		select {
		case <-s.membershipStop:
			return
		case <-time.After(2 * time.Second):
		}
	}
}

func (s *Server) requestStandbyPull(peer string) bool {
	r, ok := s.deliveryRoster()
	if !ok || !r.nodes[s.ordered.id].standby() || !r.members[peer] {
		return false
	}
	go s.pullStandby()
	return true
}

func (s *Server) pullStandby() {
	d := &s.connectionRights.delivery
	if !d.pulling.TryLock() {
		return
	}
	defer d.pulling.Unlock()
	if !s.localStandby() {
		return
	}
	if err := s.clearStandbyCopies(); err != nil {
		s.connectionRights.report(err)
		return
	}
	client := newNodeMembershipClient(s.cfg.NodeWriterConnectTo, &s.foundWriter)
	defer client.CloseIdleConnections()
	if writer := s.memberWriterURL(); writer != "" {
		s.pullConnectionRights(client, writer, true)
	}
}

// Keep an empty, valid reader slot across restarts. Erase both the inactive
// slot and the pre-continuity copies, including old operation receipts.
func (s *Server) clearStandbyCopies() error {
	d := &s.connectionRights.delivery
	if d.cleaned {
		return nil
	}
	if s.cfg.ConfigDir == "" {
		return errors.New("standby requires a configuration directory")
	}
	s.authMu.Lock()
	defer s.authMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	empty := authSnapshot{Version: 1, WriterID: s.authState.WriterID, Generation: s.authState.Generation,
		Tokens:  &managedMCPTokenState{Tokens: map[string]managedMCPToken{}},
		Clients: &oauthClientsState{Clients: map[string]oauthClientMetadata{}}}
	dirs := []string{s.cfg.ConfigDir, s.authSlotDir(0), s.authSlotDir(1)}
	if s.authInitialized {
		if err := s.writeAuthSnapshotLocked(empty, true); err != nil {
			return err
		}
	} else {
		s.installAuthMapsLocked(empty)
	}
	for _, dir := range dirs {
		info, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.IsDir() {
			return errors.New("invalid standby access directory")
		}
		for _, name := range []string{"mcp_tokens_state.json", oauthClientsStateFilename, clientAccessJournalFilename, accessProfilesStateFilename} {
			if s.authInitialized && dir == s.authSlotDir(s.authState.Slot) && (name == "mcp_tokens_state.json" || name == oauthClientsStateFilename) {
				continue
			}
			if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	d.cleaned = true
	return nil
}
