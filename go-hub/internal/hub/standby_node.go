package hub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/megamen32/gptadmin/go-shellmcp/connectionrights"
)

// A standby node serves while home is lost. It holds the signed decisions of
// home and no signing key. It accepts a connection only for a credential that
// a decision commits to, shows the executor that credential's digest, and
// never decides anything new: no new rights, no revocation, no secrets.

var (
	errStandbyHomeAccess = errors.New("this spare node does not accept access issued at home; refresh the access")
	errStandbyCredential = errors.New("this spare node does not know this credential")
	errStandbyExpired    = errors.New("the signed access of this connection has expired; home has to renew it")
)

const (
	standbyRefusalCode   = "standby_refused"
	standbyHomeMachine   = "home is unreachable; this spare node does not send commands to machines at home"
	standbyHomeUnknown   = "home is unreachable; this spare node cannot tell whether this machine is at home, so it does not send it commands"
	standbyUnverified    = "this machine does not check signed access, so this spare node does not send it commands"
	standbyUnapproved    = "home did not approve this machine with the key it reports, so this spare node does not send it commands"
	standbySecretRefusal = "home is unreachable; this spare node does not handle secrets"
	standbyChangeRefusal = "home is unreachable; this spare node cannot issue access, revoke it or change settings"
)

// entryNodes is the order the entry tries nodes in: the candidates first, then
// the standbys. Meshd moves a standby behind every candidate by itself too.
func entryNodes(r verifiedRoster) []string {
	ids := slices.Sorted(maps.Keys(r.members))
	var standbys []string
	for id, n := range r.nodes {
		if n.standby() && !r.members[id] {
			standbys = append(standbys, id)
		}
	}
	slices.Sort(standbys)
	return append(ids, standbys...)
}

// entryAdmits decides whether this node takes a connection from peer. A
// standby works from the last signed list, which candidates no longer renew
// once home is lost; its own signed decisions bound how long it serves.
func entryAdmits(r verifiedRoster, self, peer string, now int64) bool {
	if !r.nodes[peer].leaf() {
		return false
	}
	if r.nodes[self].standby() {
		return true
	}
	return r.fresh(now) && r.members[self]
}

// standbyReady is the readiness of a standby: at least one decision is still
// valid. The conditions of a candidate (a leader, shared rights) do not apply.
func standbyReady(records connectionRecords, now time.Time) bool {
	for _, record := range records {
		if !connectionrights.Revoked(record) && !connectionrights.Expired(record, now) {
			return true
		}
	}
	return false
}

// standbyCredential finds the decision a permanent token proves. Access tokens
// issued at home are refused: their signature needs a secret this node lacks.
func standbyCredential(records connectionRecords, token string, now time.Time) (connectionrights.Subject, string, error) {
	parts := strings.SplitN(token, "_", 3)
	if len(parts) != 3 || parts[0] != "gptk" || parts[1] == "" || parts[2] == "" {
		return connectionrights.Subject{}, "", errStandbyHomeAccess
	}
	sum := sha256.Sum256([]byte(token))
	digest := hex.EncodeToString(sum[:])
	subject := connectionrights.SubjectOf(connectionrights.KindToken, parts[1])
	record, known := records[subject]
	switch {
	case known && connectionrights.Revoked(record):
		return subject, "", errConnectionRevoked
	case !known || !connectionrights.Proves(record, digest):
		return subject, "", errStandbyCredential
	case connectionrights.Expired(record, now):
		return subject, "", errStandbyExpired
	}
	return subject, digest, nil
}

type standbyBinding struct {
	ProfileID  string `json:"profile_id"`
	Scope      string `json:"scope"`
	AccessMode string `json:"access_mode"`
}

// standbyOwnerProfile stands for a connection home does not narrow, such as the
// owner's own chat. Without an unrestricted profile it has no access here.
func standbyOwnerProfile(profiles map[string]AccessProfile) string {
	if profile := profiles["owner-superuser"]; oauthUnrestrictedOwnerProfile(profile) {
		return profile.ID
	}
	return ""
}

// standbyCaller is the binding home sent for the connection behind a command.
// An application has no token ID of its own, so its connection names it.
func (b connectionRightsBundle) standbyCaller(c *taskCaller) standbyBinding {
	if c == nil {
		return standbyBinding{}
	}
	if c.TokenID != "" {
		return b.Bindings[c.TokenID]
	}
	for _, app := range b.Apps {
		if c.ConnectionID != "" && app.Connection == c.ConnectionID && app.Client == c.ClientID {
			return app.Binding
		}
	}
	return standbyBinding{}
}

func (s *Server) verifyStandbyBearer(token string) (map[string]any, error) {
	bundle, records := s.connectionRights.current()
	if strings.HasPrefix(token, "bhs.") {
		return s.verifyStandbyApp(token, bundle, records, s.now())
	}
	subject, digest, err := standbyCredential(records, token, s.now())
	if err != nil {
		return nil, err
	}
	id := strings.SplitN(token, "_", 3)[1]
	binding := bundle.Bindings[id]
	if binding.ProfileID == "" || bundle.Profiles[binding.ProfileID].ID != binding.ProfileID {
		return nil, errStandbyCredential
	}
	s.connectionRights.proofs.Store(subject, digest)
	s.noteStandbySignIn(id, s.now())
	return map[string]any{"sub": "standby", "scope": binding.Scope, "access_mode": binding.AccessMode, "profile_id": binding.ProfileID, "client_id": id, "jti": id, "connection_id": id}, nil
}

// standbyProof is the digest a connection showed to this node, if any.
func (s *Server) standbyProof(subject connectionrights.Subject) string {
	digest, _ := s.connectionRights.proofs.Load(subject)
	text, _ := digest.(string)
	return text
}

// homePlace says whether the executor of a member is at home. The order
// matters: of two records with one name, the stricter one wins.
type homePlace int

const (
	placeOutside homePlace = iota
	placeUnknown
	placeHome
)

// memberPlace finds the member in the roster by its roster key. Members
// enrolled before 1279 have none, and their node_id is not a roster key, so
// their own record decides: a candidate can lead, a leaf cannot, and a record
// without an ordered role says nothing.
func memberPlace(r verifiedRoster, m *nodeMember) homePlace {
	node, listed := r.nodes[m.OrderedNodeID]
	if m.OrderedNodeID == "" {
		node, listed = r.nodes[m.NodeID]
	}
	switch {
	case listed && node.candidate(), !listed && m.OrderedNodeID == "" && m.OrderedRole == "candidate":
		return placeHome
	case listed || m.OrderedNodeID != "" || m.OrderedRole == "leaf" || m.OrderedRole == standbyRole:
		return placeOutside
	default:
		return placeUnknown
	}
}

// homeMachines places the executors of the members, by machine name.
func homeMachines(r verifiedRoster, members map[string]*nodeMember) map[string]homePlace {
	home := map[string]homePlace{}
	for _, m := range members {
		name := strings.TrimPrefix(m.Name, "shell:")
		home[name] = max(home[name], memberPlace(r, m))
	}
	return home
}

// standbyShellRefusal refuses at once what a standby must not queue.
func (s *Server) standbyShellRefusal(server string, secrets bool) string {
	if !s.localStandby() {
		return ""
	}
	if secrets {
		return standbySecretRefusal
	}
	r, _ := s.ordered.signedRoster()
	s.membershipMu.Lock()
	var members map[string]*nodeMember
	if s.membership != nil {
		members = s.membership.Nodes
	}
	home := homeMachines(r, members)
	s.membershipMu.Unlock()
	switch home[server] {
	case placeHome:
		return standbyHomeMachine
	case placeUnknown:
		return standbyHomeUnknown
	}
	s.mu.Lock()
	var identity map[string]string
	if a := s.agents["shell:"+server]; a != nil {
		identity = shellIdentityFromMap(a.Meta)
	}
	s.mu.Unlock()
	if !s.standbyMachineApproved(server, identity) {
		return standbyUnapproved
	}
	if _, verifies := s.standbyVerifiers.Load(server); !verifies {
		return standbyUnverified
	}
	return ""
}

func standbyFailure(target, message string) map[string]any {
	return map[string]any{"server_id": target, "status": "failed", "code": standbyRefusalCode, "error": message, "executed": false}
}

// leasesCommand says whether this request takes work from a queue. The other
// queue requests (what the Hub supports, receipts, results) never carry the
// capability of signed access, so a refusal would stop every executor.
func leasesCommand(r *http.Request) bool {
	name, found := strings.CutPrefix(r.URL.Path, "/queue/")
	return found && r.Method == http.MethodGet && !strings.Contains(strings.Trim(name, "/"), "/")
}

// standbyGate answers at once for what only home may do, and keeps commands
// away from executors that do not check signed access.
func (s *Server) standbyGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.localStandby() {
			next.ServeHTTP(w, r)
			return
		}
		path := r.URL.Path
		write := r.Method != http.MethodGet && r.Method != http.MethodHead
		switch {
		case strings.HasPrefix(path, "/secret-input/") || strings.HasPrefix(path, "/admin/api/secrets"):
			writeJSON(w, http.StatusForbidden, map[string]any{"code": standbyRefusalCode, "detail": standbySecretRefusal})
			return
		case path == "/oauth/token" || path == "/token":
			s.standbyRefresh(w, r)
			return
		case path == "/register" || path == "/oauth/register" || path == "/authorize" || path == "/oauth/authorize" ||
			write && strings.HasPrefix(path, "/admin/"):
			writeJSON(w, http.StatusForbidden, map[string]any{"code": standbyRefusalCode, "detail": standbyChangeRefusal})
			return
		case leasesCommand(r) && !checksConnectionRights(r):
			writeJSON(w, http.StatusConflict, map[string]any{"code": standbyRefusalCode, "detail": standbyUnverified})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// standbyStartProblem refuses the role on a machine that would see requests
// while home is alive, or that holds what only home may hold.
func standbyStartProblem(secret, shellToken, leafEntry string, self rosterNode, local, entries []netip.Addr) error {
	switch {
	case shellToken != "":
		return errors.New("a standby must not have SHELL_TOKEN")
	case secret != "":
		return errors.New("a standby must not have OAUTH_CLIENT_SECRET")
	case leafEntry != "" || self.leaf():
		return errors.New("a standby must not be an entry")
	}
	for _, addr := range local {
		if slices.Contains(entries, addr.Unmap()) {
			return errors.New("a standby must not have an entry address: " + addr.String())
		}
	}
	return nil
}

// entryAddresses are where the public name points: the entries.
func entryAddresses(ctx context.Context, origin string) []netip.Addr {
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	found, _ := net.DefaultResolver.LookupNetIP(ctx, "ip", u.Hostname())
	addrs := make([]netip.Addr, 0, len(found))
	for _, a := range found {
		addrs = append(addrs, a.Unmap())
	}
	return addrs
}

func localAddresses() []netip.Addr {
	raw, _ := net.InterfaceAddrs()
	var addrs []netip.Addr
	for _, a := range raw {
		if p, err := netip.ParsePrefix(a.String()); err == nil && !p.Addr().IsLoopback() {
			addrs = append(addrs, p.Addr().Unmap())
		}
	}
	return addrs
}
