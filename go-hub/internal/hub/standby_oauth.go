package hub

import (
	"cmp"
	"crypto/hmac"
	"crypto/sha256"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/megamen32/gptadmin/go-shellmcp/connectionrights"
)

// Indexed by refresh ID. Only the signed connection decision contains a
// commitment; neither the refresh credential nor its digest is replicated.
type standbyApp struct {
	Client     string         `json:"client"`
	Connection string         `json:"connection"`
	Audience   string         `json:"audience"`
	Expires    int64          `json:"expires"`
	Binding    standbyBinding `json:"binding"`
}

func standbyApplication(id string, t managedMCPToken, clients map[string]oauthClientMetadata, profiles map[string]AccessProfile) (standbyApp, bool) {
	connection := cmp.Or(t.OAuthBindingID, t.ClientID)
	client, ok := clients[connection]
	parent, registered := clients[t.ClientID]
	if !registered || parent.Revoked || parent.FirstGrant || !ok || client.Revoked || client.FirstGrant || t.ID != id || t.RevokedAt != 0 || t.TokenDigest == "" {
		return standbyApp{}, false
	}
	if t.OAuthBindingID != "" && (client.RegistrationID != t.ClientID || connection != oauthBindingPrefix+stableManagedConnectionID(t)) {
		return standbyApp{}, false
	}
	profileID := client.ProfileID
	if oauthHasOwnerRole(client) || profileID == "" && !client.Onboarded {
		profileID = standbyOwnerProfile(profiles)
	}
	profile := profiles[profileID]
	return standbyApp{t.ClientID, connection, t.Audience, t.ExpiresAt, standbyBinding{profileID, t.Scope, profile.AccessMode}}, profileID != "" && profile.ID == profileID
}

func (a standbyApp) subject() connectionrights.Subject {
	return connectionrights.SubjectOf(connectionrights.KindOAuth, a.Connection)
}

func (a standbyApp) until(b connectionRightsBundle, records connectionRecords, proof string, now time.Time) int64 {
	record, ok := records[a.subject()]
	if !ok || a.Binding.ProfileID == "" || b.Profiles[a.Binding.ProfileID].ID != a.Binding.ProfileID || connectionrights.Revoked(record) || connectionrights.Expired(record, now) || !connectionrights.Proves(record, proof) {
		return 0
	}
	return min(a.Expires, record.Record.NotAfter.Unix())
}

func standbyMAC(key []byte, body, proof string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(body + "\x00" + proof))
	return b64url(mac.Sum(nil))
}

func (s *Server) standbyRefresh(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost || r.ParseForm() != nil || r.PostForm.Get("grant_type") != "refresh_token" {
		writeOAuthJSON(w, oauthDiagnosticToken, 400, map[string]any{"error": "unsupported_grant_type"})
		return
	}
	client, valid := oauthTokenClientID(r)
	raw := strings.TrimSpace(r.PostForm.Get("refresh_token"))
	resource := strings.TrimRight(r.Form.Get("resource"), "/")
	parts := strings.SplitN(raw, "_", 3)
	if valid && client != "" && len(parts) == 3 && parts[0] == "gptr" && parts[1] != "" && parts[2] != "" {
		b, records := s.connectionRights.current()
		app := b.Apps[parts[1]]
		now := s.now()
		proof := sha256Hex([]byte(raw))
		end := min(now.Add(time.Hour).Unix(), app.until(b, records, proof, now))
		if app.Client == client && end > now.Unix() && (resource == "" || s.migrationEquivalentResource(app.Audience, resource)) {
			body := "bhs." + parts[1] + "." + strconv.FormatInt(end, 10)
			access := body + "." + standbyMAC(s.standbyKey(), body, proof)
			s.connectionRights.proofs.Store(app.subject(), proof)
			s.noteStandbySignIn(app.Connection, now)
			writeOAuthJSON(w, oauthDiagnosticToken, 200, map[string]any{"access_token": access, "token_type": "Bearer", "expires_in": end - now.Unix()})
			return
		}
	}
	writeOAuthJSON(w, oauthDiagnosticToken, 400, map[string]any{"error": "invalid_grant"})
}

func (s *Server) verifyStandbyApp(token string, b connectionRightsBundle, records connectionRecords, now time.Time) (map[string]any, error) {
	parts := strings.SplitN(token, ".", 4)
	if len(parts) != 4 {
		return nil, errStandbyCredential
	}
	app, ok := b.Apps[parts[1]]
	end, err := strconv.ParseInt(parts[2], 10, 64)
	if !ok || err != nil || end <= now.Unix() {
		return nil, errStandbyCredential
	}
	proof := s.standbyProof(app.subject())
	if end > app.until(b, records, proof, now) || !hmac.Equal([]byte(parts[3]), []byte(standbyMAC(s.standbyKey(), strings.Join(parts[:3], "."), proof))) {
		return nil, errStandbyCredential
	}
	return map[string]any{"sub": "standby", "standby_app": parts[1], "scope": app.Binding.Scope, "access_mode": app.Binding.AccessMode, "profile_id": app.Binding.ProfileID, "client_id": app.Client, "oauth_binding_id": app.Connection, "connection_id": app.Connection, "exp": end}, nil
}
