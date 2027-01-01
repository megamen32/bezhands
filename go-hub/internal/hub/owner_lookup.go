package hub

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"
)

// This peer endpoint accepts only exact reads. It never routes another hop.
const ownerReadPath = "/internal/owner/read"

type ownerHint struct {
	OwnerID       string `json:"owner_id,omitempty"`
	OwnerTarget   string `json:"owner_target,omitempty"`
	OwnerEndpoint string `json:"owner_endpoint,omitempty"`
}

func lookupHint(args map[string]any) ownerHint {
	return ownerHint{firstString(args, "owner_id", "owner_node_id"), firstString(args, "owner_target"), firstString(args, "owner_endpoint")}
}

type ownerRead struct {
	Action string         `json:"action"`
	ID     string         `json:"id"`
	Hint   ownerHint      `json:"owner"`
	Query  string         `json:"query,omitempty"`
	Opts   map[string]any `json:"options,omitempty"`
	RO     bool           `json:"read_only,omitempty"`
	// This binds a forwarded read to the same locally authorized profile and
	// caller. It grants no rights: the recipient authenticates the bearer.
	Principal string `json:"principal,omitempty"`
}

func (q ownerRead) kind() string {
	switch q.Action {
	case "task", "job":
		return "task"
	case "status", "read", "readAll", "search", "indexSource":
		return "content"
	}
	return ""
}

type lookupFailure struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
}

var (
	readMissing     = lookupFailure{"not_found", "no accessible record at this owner", false}
	readHistory     = lookupFailure{"history_unavailable", "The owner of this legacy ID is unknown. Supply the owner hint from the original receipt. You can send new commands to available executors.", false}
	readOffline     = lookupFailure{"owner_unavailable", "The original owner is unavailable. Retry this lookup when the owner returns. You can send new commands to available executors.", true}
	readInvalid     = lookupFailure{"invalid_arguments", "invalid or conflicting owner handle or hint", false}
	readDenied      = lookupFailure{"owner_read_denied", "The owner rejected the credential or authorization context for this task read.", false}
	readRejected    = lookupFailure{"owner_read_rejected", "The owner answered but rejected the task read's identity or authorization context.", true}
	readWrongOwner  = lookupFailure{"owner_identity_mismatch", "The answering node does not match the selected task owner.", false}
	readUnsupported = lookupFailure{"owner_read_unsupported", "The answering route does not serve the task read endpoint.", false}
	readBadReply    = lookupFailure{"owner_read_invalid_reply", "The owner route returned an invalid answer for this exact task read.", true}
	readTimedOut    = lookupFailure{"owner_read_timeout", "The task read did not return a receipt before its deadline.", true}
	readTaskStore   = lookupFailure{"task_read_persistence_failed", "The owner could not read its saved task record.", true}
)

type ownerReadReply struct {
	OwnerID string         `json:"owner_id"`
	ID      string         `json:"id"`
	Value   any            `json:"value,omitempty"`
	Failure *lookupFailure `json:"failure,omitempty"`
	Origin  string         `json:"content_origin,omitempty"`
}

func (f lookupFailure) rpc() map[string]any {
	code := -32602
	if f.Retryable {
		code = -32002
	}
	return map[string]any{"code": code, "message": f.Message, "data": f}
}

func (b *codeModeBridge) lookupError(f *lookupFailure, requestedID string) *codeModeError {
	receipt := map[string]any{"retryable": f.Retryable}
	// Only echo the caller's own handle. A missing or inaccessible row has
	// the same response and never adds owner metadata from storage.
	if f.Code != readInvalid.Code && len(requestedID) > 0 && len(requestedID) <= 256 {
		receipt["id"] = requestedID
	}
	return b.fail(f.Code, f.Message, receipt)
}

func (q *ownerRead) validate() *lookupFailure {
	if q.ID == "" || len(q.ID) > 256 || q.kind() == "" {
		return &readInvalid
	}
	h, scoped, err := decodeOwnerHandle(q.ID)
	if err != nil || scoped && (h.Kind != q.kind() || q.Hint.OwnerID != "" && q.Hint.OwnerID != h.OwnerID) {
		return &readInvalid
	}
	if scoped {
		q.Hint.OwnerID = h.OwnerID
	}
	if q.Hint.OwnerID != "" && !validOwnerID(q.Hint.OwnerID) ||
		q.Hint.OwnerTarget != "" && validateNodeMemberName(q.Hint.OwnerTarget) != nil {
		return &readInvalid
	}
	if q.Hint.OwnerEndpoint != "" {
		origin, err := validateNodeEndpointURL(q.Hint.OwnerEndpoint)
		if err != nil {
			return &readInvalid
		}
		q.Hint.OwnerEndpoint = origin
	}
	return nil
}

type lookupPeer struct {
	id, target, origin string
}

func (h ownerHint) matches(p lookupPeer) bool {
	return (h.OwnerID == "" || h.OwnerID == p.id) &&
		(h.OwnerTarget == "" || h.OwnerTarget == p.target) &&
		(h.OwnerEndpoint == "" || h.OwnerEndpoint == strings.TrimRight(p.origin, "/"))
}

func (s *Server) localLookupPeer() lookupPeer {
	name, _, _ := s.memberLocalExecutorIdentity()
	return lookupPeer{id: s.localReadbackOwnerID(), target: name, origin: s.cfg.NodePublicURL}
}

// Only the local routing table is inspected. A configured peer's physical
// route is the destination; user-supplied endpoint strings are comparisons.
func (s *Server) lookupPeer(h ownerHint) (lookupPeer, bool) {
	var match lookupPeer
	found := false
	add := func(p lookupPeer) bool {
		if !h.matches(p) {
			return true
		}
		if found && match != p {
			return false
		}
		found, match = true, p
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	candidates := make(map[string]nodePeerRoute, len(s.nodePeers)+len(s.membershipRoutes))
	for target, p := range s.nodePeers {
		candidates[target] = p
	}
	for target, p := range s.membershipRoutes {
		candidates[target] = p
	}
	for target, p := range candidates {
		// A URL-only static route has no identity pin. An explicit target
		// chooses that configured route; the handle still pins the expected
		// identity at the recipient and in the reply. Never probe by ID alone.
		expectedID := p.NodeID
		if expectedID == "" && h.OwnerTarget == target {
			expectedID = h.OwnerID
		}
		if !add(lookupPeer{expectedID, target, p.URL}) {
			return lookupPeer{}, false
		}
	}
	return match, found
}

// Older tools/call job receipts used owner_target both for transport and for
// a child/paired surface. Preserve that path when no physical Hub is identified.
func legacyJobTarget(args map[string]any) bool {
	_, scoped, _ := decodeOwnerHandle(firstString(args, "id", "job_id"))
	h := lookupHint(args)
	return !scoped && h.OwnerTarget != "" && h.OwnerID == "" && h.OwnerEndpoint == ""
}

func (s *Server) lookupJob(r *http.Request, args map[string]any) ownerReadReply {
	return s.lookupOwner(r, ownerRead{Action: "job", ID: firstString(args, "id", "job_id"), Hint: lookupHint(args), Opts: map[string]any{"detail": args["detail"]}})
}

func (s *Server) lookupOwner(r *http.Request, q ownerRead) ownerReadReply {
	if failure := q.validate(); failure != nil {
		return ownerReadReply{Failure: failure}
	}
	here := s.localLookupPeer()
	if offlineShellMCP(r) && ((q.Action != "task" && q.Action != "job") || q.Hint.OwnerID == "") {
		return ownerReadReply{Failure: &readOffline}
	}
	if offlineShellMCP(r) && !q.Hint.matches(here) {
		return s.offlineRemoteRead(r, q)
	}
	// A draining member's exact owner route is distinct from the ordinary
	// work route. Consult it before historySources interprets the missing
	// work route as a writer-local polling candidate.
	if r != nil && r.Header.Get("Authorization") != "" && r.Header.Get(nodePeerHopHeader) == "" &&
		!q.Hint.matches(here) {
		if peer, conn := s.drainingTaskOwner(q); conn != nil {
			if s.meshCoreErr != nil || s.meshCore.Verify(r.Context(), strings.TrimPrefix(peer.target, "shell:")) != nil {
				return ownerReadReply{Failure: &readOffline}
			}
			ctx, cancel := context.WithTimeout(r.Context(), ownerReadStageTimeout)
			defer cancel()
			return s.forwardOwnerRead(r.WithContext(ctx), q, peer, conn)
		}
	}
	if q.kind() == "task" && clientHistoryID(q.ID) && len(s.historySources(r, q.ID)) > 0 {
		reply := s.readAtOwner(r, q, here.id)
		if reply.Failure == &readMissing && q.Hint == (ownerHint{}) {
			reply.Failure = &readHistory
		}
		return reply
	}
	if q.Hint.matches(here) {
		reply := s.readAtOwner(r, q, here.id)
		if q.Hint == (ownerHint{}) && reply.Failure == &readMissing {
			reply.Failure = &readHistory
		}
		return reply
	}
	peer, ok := s.lookupPeer(q.Hint)
	if r == nil || r.Header.Get(nodePeerHopHeader) != "" {
		return ownerReadReply{Failure: &readOffline}
	}
	if r.Header.Get("Authorization") == "" {
		return ownerReadReply{Failure: &readMissing}
	}
	reply := ownerReadReply{Failure: &readOffline}
	if ok {
		if peer.id != "" {
			q.Hint.OwnerID = peer.id
		} else if q.Hint.OwnerTarget == "" {
			q.Hint.OwnerTarget = peer.target
		}
		reply = s.forwardOwnerRead(r, q, peer, nil)
	}
	return reply
}

// A stopped process can accept TCP without completing TLS or sending HTTP
// headers. Keep each handshake stage inside a combined MCP call's budget.
// Once the owner sends its headers retain the normal deadline for large bodies.
const ownerReadStageTimeout = 500 * time.Millisecond

// Only exact, scoped receipts can consult an independently verified draining
// member. Mutations and discovery continue using the ordinary ready routes.
func (s *Server) drainingTaskOwner(q ownerRead) (lookupPeer, *nodeConn) {
	if s.ordered == nil || !s.ordered.coordinator() || q.Action != "task" {
		return lookupPeer{}, nil
	}
	h, scoped, err := decodeOwnerHandle(q.ID)
	if err != nil || !scoped || h.Kind != "task" || h.OwnerID != q.Hint.OwnerID {
		return lookupPeer{}, nil
	}
	now := s.now()
	s.membershipMu.Lock()
	defer s.membershipMu.Unlock()
	if s.membership == nil || s.membership.WriterID == h.OwnerID {
		return lookupPeer{}, nil
	}
	m := s.membership.Nodes[h.OwnerID]
	peer, eligible := drainingReceiptPeer(m, q, now)
	if !eligible {
		return lookupPeer{}, nil
	}
	conn := s.nodeConns.get(m.Name)
	if conn == nil || conn.memberID != m.NodeID || conn.memberKeyHash != m.KeyHash {
		return lookupPeer{}, nil
	}
	return peer, conn
}

func drainingReceiptPeer(m *nodeMember, q ownerRead, now time.Time) (lookupPeer, bool) {
	h, scoped, err := decodeOwnerHandle(q.ID)
	if err != nil || !scoped || h.Kind != "task" || q.Action != "task" ||
		m == nil || h.OwnerID != m.NodeID || h.OwnerID != q.Hint.OwnerID ||
		m.State != nodeStateDraining || !m.LeaseExpires.After(now) ||
		m.LocalID == "" || m.LocalFingerprint == "" || !m.OutboundWS ||
		!containsString(m.Capabilities, "executor") || len(m.Endpoints) != 1 {
		return lookupPeer{}, false
	}
	peer := lookupPeer{id: m.NodeID, target: m.Name, origin: m.Endpoints[0]}
	return peer, q.Hint.matches(peer)
}

func (s *Server) forwardOwnerRead(r *http.Request, q ownerRead, peer lookupPeer, conn *nodeConn) ownerReadReply {
	q.Hint = forwardedOwnerHint(q, peer)
	q.RO = readOnlyExecRequest(r)
	q.Principal = operationPrincipal(r)
	body, err := json.Marshal(q)
	if err != nil {
		return ownerReadReply{Failure: &readInvalid}
	}
	w := httptest.NewRecorder()
	if conn != nil {
		if !s.forwardViaNodeConn(conn, w, r, peer.target, peer.origin, body, ownerReadPath, true) {
			return ownerReadReply{Failure: &readOffline}
		}
	} else if !s.forwardNodePeerRequest(w, r, peer.target, body, ownerReadPath) {
		return ownerReadReply{Failure: &readOffline}
	}
	return forwardedOwnerReply(q, peer, w.Code, w.Body.Bytes())
}

// The receipt's endpoint already matched a configured route. On the wire,
// pin the task owner by identity: its local public URL can be unset or
// different from the alias by which the Hub reaches it.
func forwardedOwnerHint(q ownerRead, peer lookupPeer) ownerHint {
	hint := q.Hint
	if q.Action == "task" && peer.id != "" {
		hint.OwnerID = peer.id
		hint.OwnerEndpoint = ""
	}
	return hint
}

func forwardedOwnerReply(q ownerRead, peer lookupPeer, status int, body []byte) ownerReadReply {
	failure := &readOffline
	if status == http.StatusOK {
		var reply ownerReadReply
		if decodeOwnerReply(body, &reply) == nil && reply.ID == q.ID &&
			(reply.Value != nil || reply.Failure != nil) {
			if peer.id == "" || reply.OwnerID == peer.id {
				if q.Action == "task" && reply.Failure != nil && reply.Failure.Code == readOffline.Code {
					// The receipt service answered; its own record read failed.
					reply.Failure = &readTaskStore
				}
				return reply
			}
			if q.Action == "task" {
				failure = &readWrongOwner
			}
		} else if q.Action == "task" {
			failure = &readBadReply
		}
	} else if q.Action == "task" {
		switch status {
		case http.StatusUnauthorized, http.StatusForbidden:
			failure = &readDenied
		case http.StatusNotFound, http.StatusMethodNotAllowed:
			failure = &readUnsupported
		case http.StatusGatewayTimeout:
			failure = &readTimedOut
		case http.StatusServiceUnavailable:
			// A 1279 endpoint returns this typed failure if reachable
			// but rejecting the owner hint or authorization context.
			var remote lookupFailure
			if json.Unmarshal(body, &remote) == nil {
				switch remote.Code {
				case readWrongOwner.Code:
					failure = &readWrongOwner
				case readDenied.Code:
					failure = &readDenied
				case readOffline.Code:
					failure = &readRejected
				}
			}
		}
	}
	return ownerReadReply{Failure: failure}
}

func decodeOwnerReply(data []byte, reply *ownerReadReply) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	return d.Decode(reply)
}

type ownerReadAuthorityKey struct{}

func (s *Server) ownerReadHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !s.mcpAuth(w, r) {
		return
	}
	var q ownerRead
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&q); err != nil || q.validate() != nil || q.Hint == (ownerHint{}) {
		writeJSON(w, http.StatusBadRequest, readInvalid)
		return
	}
	here := s.localLookupPeer()
	if !q.Hint.matches(here) {
		failure := readOffline
		if q.Action == "task" {
			failure = readWrongOwner
		}
		writeJSON(w, http.StatusServiceUnavailable, failure)
		return
	}
	if q.Principal == "" || q.Principal != operationPrincipal(r) {
		failure := readOffline
		if q.Action == "task" {
			failure = readDenied
		}
		writeJSON(w, http.StatusServiceUnavailable, failure)
		return
	}
	if q.RO || requestAccessMode(r) == accessModeReadonly {
		r = requestWithReadOnlyExec(r)
	}
	facade := "job"
	if q.kind() == "content" {
		facade = "exec"
		if readOnlyExecRequest(r) {
			facade = "ro"
		}
	}
	if q.Action != "task" && s.authorizePublicFacade(r, facade, nil) != nil {
		writeJSON(w, http.StatusOK, ownerReadReply{OwnerID: here.id, ID: q.ID, Failure: &readMissing})
		return
	}
	writeJSON(w, http.StatusOK, s.readAtOwner(r, q, here.id))
}

func (s *Server) readAtOwner(r *http.Request, q ownerRead, ownerID string) ownerReadReply {
	reply := ownerReadReply{OwnerID: ownerID, ID: q.ID}
	switch q.Action {
	case "task":
		value, rpcErr := s.mcpTaskGetForRequest(r, q.ID, "")
		if rpcErr == nil {
			reply.Value = value
			break
		}
		switch intFromAny(mapValue(rpcErr)["code"]) {
		case -32602:
			reply.Failure = &readMissing
		default:
			reply.Failure = &readTaskStore
		}
	case "job":
		if err := validateToolOutputDetail(q.Opts["detail"]); err != nil {
			reply.Failure = &readInvalid
			break
		}
		value, ok := s.taskReceiptForRequest(r, q.ID, q.Opts["detail"])
		if !ok {
			reply.Failure = &readMissing
		} else if firstString(mapValue(value["error"]), "code") == "task_persistence_failed" {
			reply.Failure = &readOffline
		} else {
			reply.Value = value
		}
	default:
		store, err := s.contentStoreForExec()
		if err != nil {
			reply.Failure = &readOffline
			break
		}
		b := &codeModeBridge{server: s, request: r, ctx: r.Context(), readOnly: readOnlyExecRequest(r)}
		meta, err := store.Source(operationPrincipal(r), q.ID)
		if errors.Is(err, sql.ErrNoRows) || err == nil && !b.contentSourceAllowed(meta) {
			reply.Failure = &readMissing
		} else if err != nil {
			reply.Failure = &readOffline
		} else {
			reply.Value, reply.Failure = b.readContentSource(store, meta, q)
			reply.Origin = meta.Origin
		}
	}
	return reply
}
