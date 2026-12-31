package hub

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"
	"github.com/go-webauthn/webauthn/protocol"
	webauthnlib "github.com/go-webauthn/webauthn/webauthn"

	"github.com/megamen32/gptadmin/go-shellmcp/connectionrights"
)

//go:embed rootpage
var rootPageFiles embed.FS

const (
	rootPagePath       = "/admin/root/"
	rootViewerCookie   = "bezhands_root_viewer"
	rootViewerProof    = "root-viewer"
	rootViewerTTL      = 30 * 24 * time.Hour
	rootDecisionExpiry = 5 * time.Minute
	rootDecisionBytes  = 64 << 10
	// rootDoorMeta is announced by a client that keeps everything it does for a
	// caller away from root, files and child servers included. Without it an
	// asking mode would only look like protection.
	rootDoorMeta = "root_door"
	// rootThroughService is its value where the client has no root of its own:
	// a service of the machine gives it for a permit that this Hub signs.
	rootThroughService = 2
	rootPermitTTL      = 2 * time.Minute
	// rootRunsAsMeta is the user the client itself runs as, and
	// rootChildrenMeta names its child servers that have root of their own.
	rootRunsAsMeta   = "runs_as"
	rootChildrenMeta = "root_children"
)

var errRootGone = errors.New("this request is already decided or closed")

// A stopping Hub starts nothing new. Its successor has the same questions.
var errRootUpdating = errors.New("BezHands обновляется, ответь через минуту")

var rootPageTypes = map[string]string{
	"index.html": "text/html; charset=utf-8", "style.css": "text/css; charset=utf-8",
	"app.js": "text/javascript; charset=utf-8", "worker.js": "text/javascript; charset=utf-8",
	"app.webmanifest": "application/manifest+json", "icon-180.png": "image/png", "icon-192.png": "image/png", "icon-512.png": "image/png",
}

// rootDecision is what the owner signs with a passkey. The signature belongs
// to these exact fields and to the request as it was shown.
type rootDecision struct {
	Op      string   `json:"op"` // login, allow, open, mode
	Request string   `json:"request,omitempty"`
	Digest  string   `json:"digest,omitempty"`
	Answer  string   `json:"answer,omitempty"` // once, session, all
	Machine string   `json:"machine,omitempty"`
	Mode    rootMode `json:"mode,omitempty"`
}

func (d rootDecision) kind() string {
	raw, _ := json.Marshal(d)
	return "root:" + sha256Hex(raw)
}

// rootPage holds no data by itself. The list needs an admin session or an
// earlier passkey sign-in, and each decision that gives root needs a passkey of
// its own: the admin password and the control token are known to agents.
func (s *Server) rootPage(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, rootPagePath)
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		if name == "state" {
			s.rootPageState(w, r)
			return
		}
		s.rootPageFile(w, r, firstNonEmpty(name, "index.html"))
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if origin := strings.TrimRight(r.Header.Get("Origin"), "/"); origin == "" || origin != strings.TrimRight(s.origin(r), "/") {
		rootRefuse(w, http.StatusForbidden, "same-origin browser request required")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, rootDecisionBytes)
	switch name {
	case "begin":
		s.rootDecisionBegin(w, r)
		return
	case "finish":
		s.rootDecisionFinish(w, r)
		return
	}
	if !s.rootViewer(r) {
		rootRefuse(w, http.StatusUnauthorized, "sign in first")
		return
	}
	switch name {
	case "deny":
		s.rootDeny(w, r)
	case "close":
		s.rootClose(w, r)
	case "device":
		s.rootDevice(w, r)
	default:
		http.NotFound(w, r)
	}
}

func rootRefuse(w http.ResponseWriter, status int, detail string) {
	writeJSON(w, status, map[string]any{"detail": detail})
}

func (s *Server) rootPageFile(w http.ResponseWriter, r *http.Request, name string) {
	kind, known := rootPageTypes[name]
	if !known {
		http.NotFound(w, r)
		return
	}
	data, err := rootPageFiles.ReadFile(path.Join("rootpage", name))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

func (s *Server) rootViewer(r *http.Request) bool {
	if r.Header.Get("X-GPTAdmin-Airlock-Identity") != "" {
		return false
	}
	if s.authenticatedAdminCookie(r) {
		return true
	}
	cookie, err := r.Cookie(rootViewerCookie)
	return err == nil && s.adminProofValid(cookie.Value, rootViewerProof)
}

type rootMachineView struct {
	Name   string   `json:"name"`
	Mode   rootMode `json:"mode"`
	CanAsk bool     `json:"can_ask"`
	Why    string   `json:"why,omitempty"`
	// Closed: without a choice of the owner agents have no root here at all.
	Closed bool `json:"closed,omitempty"`
	// Open names child servers that give root to whoever may call them.
	Open string `json:"open,omitempty"`
}

// rootCanAsk tells whether an asking mode would really protect a machine.
func rootCanAsk(meta map[string]any) (bool, string) {
	switch ordinary, runsAs := firstString(meta, "default_user"), firstString(meta, rootRunsAsMeta); {
	case runsAs != "" && runsAs != "root" && intFromAny(meta[rootDoorMeta]) < rootThroughService:
		return false, "BezHands здесь стоит без прав администратора, агентам их взять негде. Чтобы агент мог просить root, поставь на этой машине службу root, как написано в docs/ROOT_FROM_PHONE.md."
	case intFromAny(meta[rootDoorMeta]) < 1 && firstString(meta, "os") == "windows" && runsAs == "root":
		return false, "Клиент не может закрыть от пользователей папку со своими ключами, причина в его журнале. Пока режим спрашивает, команды там идут только от root."
	case intFromAny(meta[rootDoorMeta]) < 1:
		return false, "Клиент на машине ещё не умеет спрашивать."
	case ordinary == "" || ordinary == "root" || ordinary == "0":
		return false, "У клиента нет обычного пользователя, все команды идут от root."
	}
	return true, ""
}

func (s *Server) rootMachines(state rootState) []rootMachineView {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []rootMachineView{}
	for id, agent := range s.agents {
		name, shell := strings.CutPrefix(id, "shell:")
		if !shell || agent == nil {
			continue
		}
		can, why := rootCanAsk(agent.Meta)
		mode := state.Modes[name]
		if mode == "" {
			mode = rootModeOpen
		}
		out = append(out, rootMachineView{Name: name, Mode: mode, CanAsk: can, Why: why, Closed: intFromAny(agent.Meta[rootDoorMeta]) >= rootThroughService, Open: firstString(agent.Meta, rootChildrenMeta)})
	}
	slices.SortFunc(out, func(a, b rootMachineView) int { return strings.Compare(a.Name, b.Name) })
	return out
}

func (s *Server) rootPageState(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	enrolled := s.webAuthnEnrolled()
	if !s.rootViewer(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"detail": "sign in first", "passkey": enrolled})
		return
	}
	state, err := s.loadRootState()
	if err != nil {
		rootRefuse(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	_, public, _ := rootPushKeys(s.rootPushSecret())
	requests := []map[string]any{}
	s.mu.Lock()
	for _, q := range s.waitingRootLocked() {
		requests = append(requests, map[string]any{
			"id": q.Job, "digest": q.Digest, "machine": q.Machine, "agent": q.Agent, "user": q.User, "command": q.Command,
			"bytes": q.Bytes, "created_at": q.CreatedAt, "expires_at": q.ExpiresAt,
			// Grants do not answer in this mode, so the page offers none.
			"session": q.Asker.canHoldSession() && state.Modes[q.Machine] == rootModeWindow,
			"all":     q.Asker.Connection != "" && state.Modes[q.Machine] == rootModeWindow,
		})
	}
	s.mu.Unlock()
	grants := []rootGrant{}
	for _, grant := range state.withoutExpired(s.now()).Grants {
		grant.Connection, grant.Session = "", ""
		grants = append(grants, grant)
	}
	slices.SortFunc(grants, func(a, b rootGrant) int { return a.ExpiresAt.Compare(b.ExpiresAt) })
	writeJSON(w, http.StatusOK, map[string]any{"passkey": enrolled, "requests": requests, "grants": grants, "machines": s.rootMachines(state), "push_key": public})
}

// checkRootDecision refuses a decision that could no longer be carried out.
func (s *Server) checkRootDecision(d rootDecision) error {
	if d.Op != "login" && s.nodeDrainBlocked() {
		return errRootUpdating
	}
	switch d.Op {
	case "login":
		return nil
	case "allow":
		if !slices.Contains([]string{"once", rootGrantSession, rootGrantAll}, d.Answer) {
			return errors.New("unknown answer")
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		request, ok := s.root.requests[d.Request]
		if !ok || request.Digest != d.Digest || !s.now().Before(request.ExpiresAt) {
			return errRootGone
		}
		return nil
	case "open", "mode":
		state, err := s.loadRootState()
		if err != nil {
			return err
		}
		for _, machine := range s.rootMachines(state) {
			if machine.Name != d.Machine {
				continue
			}
			if d.Op == "open" && machine.Mode != rootModeWindow {
				return errors.New("this machine does not use windows")
			}
			if d.Op == "mode" && d.Mode != rootModeOpen && !machine.CanAsk {
				return errors.New(machine.Why)
			}
			return nil
		}
		return errors.New("unknown machine")
	}
	return errors.New("unknown decision")
}

func (s *Server) rootDecisionBegin(w http.ResponseWriter, r *http.Request) {
	var decision rootDecision
	if readJSON(r, &decision) != nil {
		rootRefuse(w, http.StatusBadRequest, "invalid decision")
		return
	}
	if !s.webAuthnEnrolled() {
		rootRefuse(w, http.StatusPreconditionFailed, "add a passkey first")
		return
	}
	if decision.Op != "login" && !s.rootViewer(r) {
		rootRefuse(w, http.StatusUnauthorized, "sign in first")
		return
	}
	if err := s.checkRootDecision(decision); err != nil {
		rootRefuse(w, http.StatusConflict, err.Error())
		return
	}
	wa, err := s.webAuthnConfigured(r)
	if err != nil {
		rootRefuse(w, http.StatusPreconditionFailed, err.Error())
		return
	}
	options, session, err := wa.BeginLogin(s.webAuthnUser(), webauthnlib.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		rootRefuse(w, http.StatusInternalServerError, "passkey check cannot start")
		return
	}
	session.Expires = s.now().Add(rootDecisionExpiry)
	if err := s.setWebAuthnSession(w, r, webAuthnSession{Kind: decision.kind(), Session: *session}); err != nil {
		rootRefuse(w, http.StatusServiceUnavailable, "passkey check cannot start")
		return
	}
	writeJSON(w, http.StatusOK, options)
}

func (s *Server) rootDecisionFinish(w http.ResponseWriter, r *http.Request) {
	var signed struct {
		Decision  rootDecision    `json:"decision"`
		Assertion json.RawMessage `json:"assertion"`
	}
	if readJSON(r, &signed) != nil {
		rootRefuse(w, http.StatusBadRequest, "invalid decision")
		return
	}
	session, ok := s.takeWebAuthnSession(r, signed.Decision.kind())
	if !ok || !s.now().Before(session.Expires) || !s.validPasskeyAssertion(r, session, signed.Assertion) {
		s.authAudit("root_decision_denied", r, map[string]any{"op": signed.Decision.Op, "job_id": signed.Decision.Request})
		rootRefuse(w, http.StatusForbidden, "the passkey did not confirm this decision")
		return
	}
	if signed.Decision.Op == "login" {
		expires := time.Now().Add(rootViewerTTL)
		http.SetCookie(w, &http.Cookie{Name: rootViewerCookie, Value: s.signAdminProof(rootViewerProof, expires), Path: rootPagePath, MaxAge: int(rootViewerTTL.Seconds()), HttpOnly: true, Secure: isSecureRequest(r) || strings.HasPrefix(s.origin(r), "https://"), SameSite: http.SameSiteStrictMode})
		s.startAdminSession(w, r)
		s.authAudit("admin_login_ok", r, map[string]any{"auth_kind": "passkey"})
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	if err := s.applyRootDecision(signed.Decision); err != nil {
		status := http.StatusServiceUnavailable
		if errors.Is(err, errRootGone) {
			status = http.StatusConflict
		}
		rootRefuse(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) applyRootDecision(d rootDecision) error {
	if err := s.checkRootDecision(d); err != nil {
		return err
	}
	now := s.now()
	switch d.Op {
	case "allow":
		s.mu.Lock()
		request := s.root.requests[d.Request]
		s.mu.Unlock()
		if d.Answer != "once" {
			if err := s.grantRoot(d.Answer, request.Machine, request.Agent, request.Asker, now); err != nil {
				return err
			}
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if err := s.releaseRootLocked(d.Request, d.Answer == "once"); err != nil && !(d.Answer != "once" && errors.Is(err, errRootGone)) {
			return err
		}
		fields := rootAuditFields(request)
		fields["answer"] = d.Answer
		s.addAuditLocked("root_allowed", fields)
		return nil
	case "open":
		if err := s.grantRoot(rootGrantAll, d.Machine, "", rootAsker{}, now); err != nil {
			return err
		}
		s.addSecurityAudit("root_opened", map[string]any{"server": d.Machine})
		return nil
	}
	if err := s.changeRootState(func(state rootState) (rootState, error) { return state.withMode(d.Machine, d.Mode, now) }); err != nil {
		return err
	}
	s.addSecurityAudit("root_mode_changed", map[string]any{"server": d.Machine, "mode": d.Mode})
	s.mu.Lock()
	s.root.modeChanges++
	s.cond.Broadcast()
	s.mu.Unlock()
	return s.releaseCovered()
}

func (s *Server) grantRoot(scope, machine, agent string, asker rootAsker, now time.Time) error {
	grant, err := newRootGrant(newID(), scope, machine, agent, asker, now)
	if err != nil {
		return err
	}
	if err := s.changeRootState(func(state rootState) (rootState, error) { return state.withGrant(grant, now) }); err != nil {
		return err
	}
	return s.releaseCovered()
}

func (s *Server) releaseCovered() error {
	state, err := s.loadRootState()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.releaseCoveredLocked(state)
}

// rootDeny and rootClose only take root away, so a signed-in page is enough.
func (s *Server) rootDeny(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Request string `json:"request"`
	}
	if readJSON(r, &in) != nil {
		rootRefuse(w, http.StatusBadRequest, "invalid request")
		return
	}
	s.mu.Lock()
	request, ok := s.root.requests[in.Request]
	var err error
	if ok {
		if err = s.failRootLocked(in.Request, "root_denied", "the owner said no"); err == nil {
			s.addAuditLocked("root_denied", rootAuditFields(request))
		}
	}
	s.mu.Unlock()
	switch {
	case !ok:
		rootRefuse(w, http.StatusConflict, errRootGone.Error())
	case err != nil:
		rootRefuse(w, http.StatusServiceUnavailable, "the answer was not saved")
	default:
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

func (s *Server) rootClose(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Grant string `json:"grant"`
	}
	if readJSON(r, &in) != nil || in.Grant == "" {
		rootRefuse(w, http.StatusBadRequest, "invalid request")
		return
	}
	now := s.now()
	err := s.changeRootState(func(state rootState) (rootState, error) {
		next := state.withoutExpired(now)
		delete(next.Grants, in.Grant)
		return next, nil
	})
	if err != nil {
		rootRefuse(w, http.StatusServiceUnavailable, "the permission was not closed: "+err.Error())
		return
	}
	s.addSecurityAudit("root_closed", map[string]any{"grant": in.Grant})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) rootDevice(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Remove       bool                 `json:"remove"`
		Subscription webpush.Subscription `json:"subscription"`
	}
	if readJSON(r, &in) != nil || !validPushSubscription(in.Subscription) {
		rootRefuse(w, http.StatusBadRequest, "unsupported subscription")
		return
	}
	err := s.changeRootState(func(state rootState) (rootState, error) {
		if in.Remove {
			return state.withoutDevices(sha256Hex([]byte(in.Subscription.Endpoint))), nil
		}
		return state.withDevice(in.Subscription)
	})
	if err != nil {
		rootRefuse(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// validPasskeyAssertion accepts only a fresh answer with the face, finger or
// PIN of the owner to the challenge kept in session.
func (s *Server) validPasskeyAssertion(r *http.Request, session webauthnlib.SessionData, assertion []byte) bool {
	wa, err := s.webAuthnConfigured(r)
	if err != nil || session.Challenge == "" {
		return false
	}
	body := r.Clone(r.Context())
	body.Body = io.NopCloser(bytes.NewReader(assertion))
	body.ContentLength = int64(len(assertion))
	parsed, err := protocol.ParseCredentialRequestResponse(body)
	if err != nil {
		return false
	}
	s.credentialWrite.Lock()
	defer s.credentialWrite.Unlock()
	credential, err := wa.ValidateLogin(s.webAuthnUser(), session, parsed)
	return err == nil && credential.Flags.UserVerified && !credential.Authenticator.CloneWarning && s.recordAssertion(*credential) == nil
}

// addRootPermit signs the owner's answer for a machine whose client has no
// root. Without an answer there is nothing to sign: such a machine is closed
// until the owner chooses a mode for it.
func (s *Server) addRootPermit(payload map[string]any, job *shellJob) {
	agent := s.agents["shell:"+job.Server]
	if !job.RootAllowed || agent == nil || intFromAny(agent.Meta[rootDoorMeta]) < rootThroughService {
		return
	}
	if signer, err := connectionrights.SigningKey(s.cfg.OAuthClientSecret); err == nil {
		payload[connectionrights.RootField] = connectionrights.SignRoot(signer, job.Server, job.ID, s.now().Add(rootPermitTTL))
	}
}
