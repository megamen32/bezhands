package hub

import (
	"bytes"
	"crypto/hmac"
	"io"
	"net/http"
	"strings"

	"github.com/go-webauthn/webauthn/protocol"
	webauthnlib "github.com/go-webauthn/webauthn/webauthn"
)

func (s *Server) vaultReveal(w http.ResponseWriter, r *http.Request, in vaultAction) {
	cookie, err := r.Cookie(adminSessionCookieName)
	deny := func() { writeJSON(w, 403, map[string]any{"detail": "fresh owner verification required"}) }
	if err != nil || strings.TrimSpace(s.cfg.AdminPassword) == "" || r.Header.Get("X-GPTAdmin-Airlock-Identity") != "" || !isSecureRequest(r) {
		deny()
		return
	}
	kind := "vault:reveal:" + sha256Hex([]byte(cookie.Value+"\x00"+in.Ref))
	if in.Action == "reveal_begin" {
		if in.Password != "" || len(in.Assertion) != 0 || s.secretStore.adminOwner(in.Ref) == "" {
			deny()
			return
		}
		var session webauthnlib.SessionData
		var options any = passwordProof(s.securitySnapshot())
		if s.webAuthnEnrolled() {
			wa, e := s.webAuthnConfigured(r)
			if e != nil {
				deny()
				return
			}
			assertion, challenge, e := wa.BeginLogin(s.webAuthnUser(), webauthnlib.WithUserVerification(protocol.VerificationRequired))
			if e != nil {
				deny()
				return
			}
			session = *challenge
			options = assertion
		}
		session.Expires = s.now().Add(webAuthnSessionTTL)
		if s.setWebAuthnSession(w, r, webAuthnSession{Kind: kind, Session: session}) != nil {
			deny()
			return
		}
		writeJSON(w, 200, options)
		return
	}
	session, ok := s.takeWebAuthnSession(r, kind)
	if !ok || !s.now().Before(session.Expires) || !s.verifyVaultOwner(r, in, session) {
		s.authAudit("vault_reveal_denied", r, revealEvent(in.Ref, s.secretStore.adminOwner(in.Ref)))
		deny()
		return
	}
	owner := s.secretStore.adminOwner(in.Ref)
	if owner == "" {
		deny()
		return
	}
	value, err := s.secretStore.Resolve(in.Ref, owner)
	if err != nil {
		deny()
		return
	}
	event := revealEvent(in.Ref, owner)
	event["actor"] = "owner"
	s.authAudit("vault_reveal", r, event)
	writeJSON(w, 200, map[string]any{"value": value})
}

// passwordNeedsCode tells whether the password alone does not prove the owner.
func passwordNeedsCode(state securitySettings) bool {
	return !state.MFAEnrolledAt.IsZero() || state.Preset == securityPresetLockedDown
}

// passwordProof tells the page what to ask for, so that it asks for a code only
// where one is set up.
func passwordProof(state securitySettings) map[string]any {
	proof := map[string]any{"password": true}
	if passwordNeedsCode(state) {
		proof["code"] = "required"
		if state.TOTPSecret == "" {
			proof["code"] = "missing"
		}
	}
	return proof
}

func (s *Server) verifyVaultOwner(r *http.Request, in vaultAction, session webauthnlib.SessionData) bool {
	if len(in.Assertion) == 0 {
		if session.Challenge != "" || s.webAuthnEnrolled() || !hmac.Equal([]byte(in.Password), []byte(s.cfg.AdminPassword)) {
			return false
		}
		state := s.securitySnapshot()
		return !passwordNeedsCode(state) || state.TOTPSecret != "" && validTOTPCode(state.TOTPSecret, in.Code, s.now())
	}
	if session.Challenge == "" || in.Password != "" || !s.webAuthnEnrolled() {
		return false
	}
	wa, err := s.webAuthnConfigured(r)
	if err != nil {
		return false
	}
	body := r.Clone(r.Context())
	body.Body = io.NopCloser(bytes.NewReader(in.Assertion))
	body.ContentLength = int64(len(in.Assertion))
	parsed, err := protocol.ParseCredentialRequestResponse(body)
	if err != nil {
		return false
	}
	s.credentialWrite.Lock()
	defer s.credentialWrite.Unlock()
	credential, err := wa.ValidateLogin(s.webAuthnUser(), session, parsed)
	return err == nil && credential.Flags.UserVerified && !credential.Authenticator.CloneWarning && s.recordAssertion(*credential) == nil
}
