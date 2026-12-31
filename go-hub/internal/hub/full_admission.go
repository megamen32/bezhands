package hub

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	fullAdmissionTool     = "full_admission"
	fullAdmissionPath     = "/admin/api/nodes/full-admission"
	fullAdmissionBearer   = "full:"
	invitationIndexPrefix = "full-invite:"
	// Bound writer storage and the owner list even when the entrance is public.
	fullAdmissionMax = 64
	fullAdmissionTTL = 15 * time.Minute
)

var fullAdmissionName = regexp.MustCompile(`^shell:[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)

func validFullAdmissionName(name string) bool {
	return fullAdmissionName.MatchString(name) && validateNodeMemberName(name) == nil
}

type fullAdmission struct {
	ID          string `json:"request_id"`
	NodeID      string `json:"node_id,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Approved    bool   `json:"approved,omitempty"`
	Revoked     bool   `json:"revoked,omitempty"`
}

func (a *fullAdmission) matches(req nodeJoinRequest) bool {
	return a != nil && a.NodeID == req.NodeID && a.Fingerprint == req.OrderedNodeID && req.OrderedRole == "candidate"
}

func (a *fullAdmission) allows(req nodeJoinRequest) bool {
	return a.matches(req) && a.Approved && !a.Revoked
}

func fullAdmissionStatus(g *nodeJoinGrant, now time.Time) string {
	switch {
	case g.Admission.Revoked:
		return "revoked"
	case g.Used:
		return "consumed"
	case !now.Before(g.ExpiresAt):
		return "expired"
	case !g.Admission.Approved:
		return "pending"
	case g.Admission.Fingerprint == "":
		return "invited"
	default:
		return "approved"
	}
}

func fullAdmissionRow(g *nodeJoinGrant, now time.Time) map[string]any {
	return map[string]any{"request_id": g.Admission.ID, "name": g.Name, "fingerprint": g.Admission.Fingerprint,
		"status": fullAdmissionStatus(g, now), "role": "candidate", "position": "last", "expires_at": g.ExpiresAt.Unix()}
}

func invitationUsable(grants map[string]*nodeJoinGrant, invitation, name string, now time.Time) bool {
	invite := grants[invitationIndexPrefix+hashNodeSecret(invitation)]
	return invite != nil && invite.Name == name && fullAdmissionStatus(invite, now) == "invited"
}

// Refusing an invitation writes nothing, so it does not wait for the writer.
func (s *Server) invitationUsable(invitation, name string, now time.Time) bool {
	s.membershipMu.Lock()
	defer s.membershipMu.Unlock()
	if s.membership == nil {
		return false
	}
	grants, _ := fullAdmissionGrants(s.membership.Grants, now)
	return invitationUsable(grants, invitation, name, now)
}

func editFullAdmission(g *nodeJoinGrant, action, fingerprint string, now time.Time) (*nodeJoinGrant, bool) {
	status := fullAdmissionStatus(g, now)
	next, admission := *g, *g.Admission
	switch action {
	case "approve":
		if status != "pending" || fingerprint != admission.Fingerprint {
			return nil, false
		}
		admission.Approved = true
	case "revoke":
		if status != "pending" && status != "approved" && status != "invited" {
			return nil, false
		}
		admission.Revoked = true
	default:
		return nil, false
	}
	next.Admission = &admission
	return &next, true
}

func (s *Server) commitFullAdmissionLocked(grants map[string]*nodeJoinGrant) error {
	next := *s.membership
	next.Grants = grants
	if err := s.persistMembershipStateLocked(&next); err != nil {
		return err
	}
	s.membership = &next
	return nil
}

func fullAdmissionGrants(grants map[string]*nodeJoinGrant, now time.Time) (map[string]*nodeJoinGrant, int) {
	next := maps.Clone(grants)
	if next == nil {
		next = make(map[string]*nodeJoinGrant)
	}
	size := 0
	for key, grant := range next {
		if grant == nil || grant.Admission == nil {
			continue
		}
		if !now.Before(grant.ExpiresAt.Add(nodeGrantRetention)) {
			delete(next, key)
		} else {
			size++
		}
	}
	return next, size
}

func admissionRequestAllowed(req nodeJoinRequest, g *nodeJoinGrant, now time.Time) bool {
	return g != nil && g.Admission.matches(req) && g.Name == req.Name &&
		!g.Admission.Revoked && (!g.Used || g.PendingInvitation != "") && now.Before(g.ExpiresAt)
}

func fullAdmissionCollision(state *nodeMembershipState, roster verifiedRoster, req nodeJoinRequest, now time.Time) bool {
	if roster.nodes[req.OrderedNodeID].ID != "" || slices.Contains(roster.Revoked, req.OrderedNodeID) || state.Nodes[req.NodeID] != nil {
		return true
	}
	for _, g := range state.Grants {
		if g != nil && g.Admission != nil && ((g.Admission.NodeID == req.NodeID && now.Before(g.ExpiresAt.Add(nodeGrantRetention))) ||
			(g.Admission.Fingerprint == req.OrderedNodeID && !g.Admission.Revoked && !g.Used && now.Before(g.ExpiresAt))) {
			return true
		}
	}
	return false
}

func (s *Server) fullAdmissionHTTP(w http.ResponseWriter, r *http.Request) {
	reply := func(code int, detail string) { writeJSON(w, code, map[string]any{"detail": detail}) }
	if r.Method != http.MethodPost {
		reply(http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req nodeJoinRequest
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil ||
		!orderedJoinKey(req.NodeKey) || !orderedJoinKey(req.OrderedNodeID) ||
		len(req.NodeID) != 32 || strings.TrimLeft(req.NodeID, "0123456789abcdef") != "" ||
		req.OrderedRole != "candidate" || !validFullAdmissionName(req.Name) {
		reply(http.StatusBadRequest, "valid Full Candidate device identity required")
		return
	}
	o := s.ordered
	auth := r.Header.Get("Authorization")
	invitation, _ := strings.CutPrefix(auth, "Bearer ")
	if auth != "" && !orderedJoinKey(invitation) {
		reply(http.StatusForbidden, "invalid Full invitation")
		return
	}
	now := s.now()
	if invitation != "" && !s.invitationUsable(invitation, req.Name, now) {
		reply(http.StatusForbidden, "Full invitation is invalid, revoked, expired or used")
		return
	}
	if !s.fullAdmissionAvailable() {
		reply(http.StatusServiceUnavailable, "Full admission requires the current ordered writer")
		return
	}
	roster, err := o.signedRoster()
	if err != nil {
		reply(http.StatusServiceUnavailable, "signed roster unavailable")
		return
	}
	writable := o.writable() == nil && !s.nodeDrainBlocked()
	index := nodeGrantIndex(fullAdmissionBearer+req.NodeKey, false)
	s.membershipMu.Lock()
	defer s.membershipMu.Unlock()
	if g := s.membership.Grants[index]; g != nil {
		if !admissionRequestAllowed(req, g, now) {
			reply(http.StatusForbidden, "Full request is not available for this identity")
			return
		}
		out := fullAdmissionRow(g, now)
		if g.Used && g.PendingInvitation != "" {
			out["status"] = "approved"
		}
		out["ordered_domain_pubkey"] = strings.TrimSpace(o.rosterFiles.Pin)
		writeJSON(w, http.StatusOK, out)
		return
	}
	if !writable {
		reply(http.StatusServiceUnavailable, "Full admission requires the current ordered writer")
		return
	}
	if fullAdmissionCollision(s.membership, roster, req, now) {
		reply(http.StatusConflict, "Full identity already requested, admitted or revoked")
		return
	}
	grants, size := fullAdmissionGrants(s.membership.Grants, now)
	id := req.NodeID
	g := &nodeJoinGrant{Name: req.Name, SecretHash: index, IssuedAt: now, ExpiresAt: now.Add(fullAdmissionTTL),
		Admission: &fullAdmission{ID: id, NodeID: req.NodeID, Fingerprint: req.OrderedNodeID}}
	if invitation != "" {
		inviteIndex := invitationIndexPrefix + hashNodeSecret(invitation)
		if !invitationUsable(grants, invitation, req.Name, now) {
			reply(http.StatusForbidden, "Full invitation is invalid, revoked, expired or used")
			return
		}
		invite := grants[inviteIndex]
		used := *invite
		used.Used, used.UsedBy, used.UsedAt = true, req.NodeID, now
		grants[inviteIndex] = &used
		g.Admission.Approved, g.ExpiresAt = true, invite.ExpiresAt
	}
	if size >= fullAdmissionMax {
		reply(http.StatusServiceUnavailable, "Full admission inbox is full; try again after requests expire")
		return
	}
	grants[index] = g
	if s.commitFullAdmissionLocked(grants) != nil {
		reply(http.StatusServiceUnavailable, "Full admission request was not confirmed; retry with the same device identity")
		return
	}
	out := fullAdmissionRow(g, now)
	out["ordered_domain_pubkey"] = strings.TrimSpace(o.rosterFiles.Pin)
	writeJSON(w, http.StatusOK, out)
}

func fullAdmissionDefinition() map[string]any {
	text := map[string]any{"type": "string"}
	return map[string]any{"name": fullAdmissionTool,
		"description": "Full Candidate enrollment. Ask the installer operator for the request ID and fingerprint. List the pending requests and read-only signed composition (priorities, leader and freshness). Approve exactly the matching request; the installer must then resume. Revoke a pending approval or unused invitation by request ID. Invite optionally preapproves a name via a single-use private link; set ttl_seconds (1–900) and a unique operation_key. Do not copy the link into shared logs.",
		"inputSchema": map[string]any{"type": "object", "required": []string{"action"}, "additionalProperties": false,
			"properties": map[string]any{
				"action":     map[string]any{"type": "string", "enum": []string{"list", "approve", "revoke", "invite"}},
				"request_id": text, "fingerprint": text, "name": text, "operation_key": text,
				"ttl_seconds": map[string]any{"type": "integer", "minimum": 1, "maximum": 900},
			}}}
}

func (s *Server) fullAdmissionAvailable() bool {
	return s.ordered != nil && s.ordered.signedRoster != nil && s.membershipLoadErr == nil
}

func (s *Server) fullAdmissionOwner(r *http.Request) bool {
	if !s.requestHasAdminRole(r) {
		return false
	}
	if p, bound := AccessProfileFromRequest(r); bound && (!oauthUnrestrictedOwnerProfile(p) || p.ApprovalMode != approvalModeUnrestricted) {
		return false
	}
	claims, _ := r.Context().Value(authClaimsContextKey{}).(map[string]any)
	s.mu.Lock()
	defer s.mu.Unlock()
	if record, ok := s.managedMCP[firstString(claims, "jti")]; ok {
		return record.Role == "owner" && record.RevokedAt == 0
	}
	return oauthHasOwnerRole(s.oauthClients[oauthConnectionID(claims)])
}

func (s *Server) fullAdmissionList(r *http.Request, now time.Time) (map[string]any, error) {
	o := s.ordered
	roster, err := o.signedRoster()
	if err != nil {
		return nil, errors.New("signed roster unavailable")
	}
	candidates := make([]map[string]any, 0, len(roster.members))
	for _, raw := range roster.Nodes {
		var candidate struct {
			Fingerprint string `json:"node_id"`
			Name        string `json:"name"`
			Priority    uint32 `json:"priority"`
		}
		if json.Unmarshal(raw, &candidate) != nil {
			return nil, errors.New("invalid signed candidate")
		}
		if roster.members[candidate.Fingerprint] {
			candidates = append(candidates, map[string]any{"name": candidate.Name, "fingerprint": candidate.Fingerprint, "priority": candidate.Priority})
		}
	}
	slices.SortFunc(candidates, func(a, b map[string]any) int {
		x, y := a["priority"].(uint32), b["priority"].(uint32)
		if x < y {
			return -1
		}
		if x > y {
			return 1
		}
		return strings.Compare(firstString(a, "fingerprint"), firstString(b, "fingerprint"))
	})
	view := o.viewContext(r.Context())
	requests := []map[string]any{}
	s.membershipMu.Lock()
	for _, g := range s.membership.Grants {
		if g != nil && g.Admission != nil && now.Before(g.ExpiresAt.Add(nodeGrantRetention)) {
			requests = append(requests, fullAdmissionRow(g, now))
		}
	}
	s.membershipMu.Unlock()
	slices.SortFunc(requests, func(a, b map[string]any) int {
		return strings.Compare(firstString(a, "request_id"), firstString(b, "request_id"))
	})
	return map[string]any{"status": "ok", "requests": requests, "candidates": candidates, "leader": view.Roles["coordinator"].Owner,
		"roster": map[string]any{"serial": roster.Serial, "issued_at": roster.Issued, "expires_at": roster.Expires,
			"fresh": roster.fresh(now.Unix())}}, nil
}

func fullAdmissionInvitation(args map[string]any, origin string, now time.Time, secret string) (*nodeJoinGrant, string, error) {
	name, operation := firstString(args, "name"), firstString(args, "operation_key")
	ttl := intFromAny(args["ttl_seconds"])
	origin, originErr := validateNodeEndpointURL(origin)
	if originErr != nil || !strings.HasPrefix(origin, "https://") || !validFullAdmissionName(name) ||
		len(operation) < 16 || len(operation) > 128 || ttl < 1 || ttl > int(fullAdmissionTTL/time.Second) {
		return nil, "", errors.New("invite requires HTTPS, name shell:<name>, ttl_seconds 1–900 and a unique operation_key")
	}
	index := invitationIndexPrefix + hashNodeSecret(secret)
	id := "invite-" + hashNodeSecret(operation)[:32]
	return &nodeJoinGrant{Name: name, SecretHash: index, IssuedAt: now, ExpiresAt: now.Add(time.Duration(ttl) * time.Second),
		Admission: &fullAdmission{ID: id, Approved: true}}, origin + "/#full-invitation=" + secret, nil
}

func (s *Server) callFullAdmission(r *http.Request, args map[string]any) map[string]any {
	fail := func(detail string) map[string]any {
		return map[string]any{"status": "failed", "executed": false, "error": detail}
	}
	if !s.fullAdmissionOwner(r) || authorizeToolAction(r, "hub", fullAdmissionTool, args) != nil {
		return fail("Full admission requires a current unrestricted owner connection")
	}
	o := s.ordered
	if !s.fullAdmissionAvailable() {
		return fail("ordered Full admission unavailable")
	}
	now := s.now()
	action := firstString(args, "action")
	if action == "list" {
		result, err := s.fullAdmissionList(r, now)
		if err != nil {
			return fail(err.Error())
		}
		return result
	}
	if o.writable() != nil || s.nodeDrainBlocked() {
		return fail("Full admission writes require the current ordered writer")
	}
	if action == "approve" || action == "invite" {
		roster, err := o.signedRoster()
		if err != nil {
			return fail("signed roster unavailable")
		}
		if _, err := os.Stat(o.rosterFiles.signingKey(roster)); err != nil {
			return fail("current writer cannot sign Full Candidate admissions")
		}
	}
	var invite *nodeJoinGrant
	var link string
	id := firstString(args, "request_id")
	if action == "invite" {
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			return fail("cannot generate invitation")
		}
		var err error
		invite, link, err = fullAdmissionInvitation(args, s.origin(r), now, hex.EncodeToString(raw))
		if err != nil {
			return fail(err.Error())
		}
		id = invite.Admission.ID
	}
	s.membershipMu.Lock()
	defer s.membershipMu.Unlock()
	grants, size := fullAdmissionGrants(s.membership.Grants, now)
	for key, g := range grants {
		if g == nil || g.Admission == nil || g.Admission.ID != id {
			continue
		}
		if invite != nil {
			return fail("invitation operation_key already used; list or revoke " + id)
		}
		next, ok := editFullAdmission(g, action, firstString(args, "fingerprint"), now)
		if !ok {
			return fail("request is not actionable for this ID and fingerprint")
		}
		grants[key] = next
		if s.commitFullAdmissionLocked(grants) != nil {
			return fail("write not confirmed; list requests before retrying")
		}
		return fullAdmissionRow(next, now)
	}
	if invite != nil && size < fullAdmissionMax {
		grants[invite.SecretHash] = invite
		if s.commitFullAdmissionLocked(grants) != nil {
			return fail("write not confirmed; list requests before retrying")
		}
		out := fullAdmissionRow(invite, now)
		out["invitation_url"] = link
		return out
	}
	return fail("unknown request ID or Full admission inbox full")
}
