package hub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"regexp"
)

// Native hints are untrusted, client-declared diagnostics. They neither prove
// a native session exists nor participate in task identity, permissions or ACLs.
type executionOrigin struct {
	ConnectionID        string `json:"connection_id,omitempty"`
	ConnectionName      string `json:"connection_name,omitempty"`
	ProfileName         string `json:"profile_name,omitempty"`
	Source              string `json:"source"`
	ClientID            string `json:"client_id"`
	Subject             string `json:"subject"`
	ProfileID           string `json:"profile_id"`
	ProfileVersion      int64  `json:"profile_version"`
	NativeHarnessHint   string `json:"native_harness_hint"`
	NativeSessionHint   string `json:"native_session_hint"`
	NativeSessionStatus string `json:"native_session_status"`
	MCPSessionHash      string `json:"mcp_session_hash"`
	// What the calling chat client said about itself; see caller_chat.go.
	CallerClient        string `json:"caller_client,omitempty"`
	CallerSession       string `json:"caller_session,omitempty"`
	CallerSessionSource string `json:"caller_session_source,omitempty"`
	CallerAccount       string `json:"caller_account,omitempty"`
	// ClientMeta travels to the executor with one queued child call. It is not
	// part of a saved caller and never enters a log.
	ClientMeta map[string]any `json:"client_meta,omitempty"`
}

func (o *executionOrigin) setCallerChat(chat callerChat) {
	o.CallerClient, o.CallerSession = chat.Client, chat.Session
	o.CallerSessionSource, o.CallerAccount = chat.SessionSource, chat.Account
}

type launchConnectionKey struct{}

// Only registration metadata supplies labels. Redirect paths and queries can contain capabilities.
func launchConnection(id, tokenID string, clients map[string]oauthClientMetadata, record managedMCPToken, managed bool) executionOrigin {
	if managed && tokenID != "" && record.ClientID == id {
		return executionOrigin{ConnectionID: tokenID, ConnectionName: nameManagedConnection(record).Name}
	}
	if _, registered := clients[id]; !registered || tokenID != "" || id == "" {
		return executionOrigin{}
	}
	return executionOrigin{ConnectionID: id, ConnectionName: nameOAuthConnection(id, clients).Name}
}

func (s *Server) withLaunchConnection(r *http.Request, claims map[string]any) *http.Request {
	id, tokenID := oauthConnectionID(claims), firstString(claims, "jti")
	s.mu.Lock()
	client, registered := s.oauthClients[id]
	record, managed := s.managedMCP[tokenID]
	personal := AccessProfile{}
	if managed && record.Role == "owner" && record.RevokedAt == 0 && record.ClientID == id {
		if profile, ok := AccessProfileFromRequest(r); ok && profile.ID == record.ProfileID {
			personal = profile
		}
	} else if !managed && registered {
		if oauthHasFullOwnerShape(client) && oauthUnrestrictedOwnerProfile(s.accessProfiles["owner-superuser"]) {
			personal = s.accessProfiles["owner-superuser"]
		} else if !client.Revoked && client.Role == "client" && client.Onboarded &&
			client.ProfileID != "" && client.ConsentProfileID == client.ProfileID {
			// A consent-managed named reconnect keeps the exact current bound
			// profile. No owner role or unrelated profile is inferred.
			profile := s.accessProfiles[client.ProfileID]
			if bound, ok := AccessProfileFromRequest(r); ok && bound.ID == profile.ID && oauthUnrestrictedOwnerProfile(profile) {
				personal = profile
			}
		}
	}
	origin := launchConnection(id, tokenID, s.oauthClients, record, managed)
	s.mu.Unlock()
	r = withOwnerChat(r, ownerChat{Is: !managed && registered && oauthHasOwnerRole(client), SecretSet: client.SecretSet})
	if managed && personal.ID == "" {
		// A regular verified managed connection may use its own already scoped
		// child. Clearing this root keeps that profile fallback but cannot mint
		// an implicit personal connection from the root facade.
		r = r.WithContext(context.WithValue(r.Context(), personalRootKey{}, nil))
	} else {
		// The empty OAuth result is authoritative: stale or absent consent
		// must not fall through to the ordinary bound profile.
		r = r.WithContext(context.WithValue(r.Context(), personalRootKey{}, personal))
	}
	return r.WithContext(context.WithValue(r.Context(), launchConnectionKey{}, origin))
}

const executionOriginUUID = `[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`

var executionOriginNativeSession = regexp.MustCompile(`^(` + executionOriginUUID + `|sess_` + executionOriginUUID + `|ses_[0-9a-f]{12}[A-Za-z0-9]{14})$`)
var executionOriginHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

func executionHarnessHint(raw string) string {
	switch raw {
	case "codex", "claude", "claude-code", "opencode", "zcode", "hermes", "openclaw":
		return raw
	default:
		return ""
	}
}

func executionNativeSessionHint(raw string) string {
	if len(raw) > 80 || !executionOriginNativeSession.MatchString(raw) {
		return ""
	}
	return raw
}

func captureExecutionOrigin(r *http.Request, caller *taskCaller) *executionOrigin {
	if r == nil || caller == nil {
		return nil
	}
	origin := executionOriginForCaller(caller)
	origin.Source = "authenticated_mcp"
	if saved, ok := r.Context().Value(launchConnectionKey{}).(executionOrigin); ok {
		origin.ConnectionID, origin.ConnectionName = saved.ConnectionID, saved.ConnectionName
	}
	if profile, ok := AccessProfileFromRequest(r); ok {
		origin.ProfileName = redactConsoleMessage(profile.Name)
	}
	origin.NativeHarnessHint = executionHarnessHint(r.Header.Get("X-GptAdmin-Harness"))
	origin.NativeSessionHint = executionNativeSessionHint(r.Header.Get("X-GptAdmin-Native-Session-Id"))
	origin.NativeSessionStatus = "not_supplied"
	if origin.NativeSessionHint != "" {
		origin.NativeSessionStatus = "client_declared"
	}
	if session := r.Header.Get("Mcp-Session-Id"); session != "" {
		digest := sha256.Sum256([]byte(session))
		origin.MCPSessionHash = hex.EncodeToString(digest[:])
	}
	origin.setCallerChat(callerChatFromRequest(r))
	return &origin
}

// Render from the persisted caller, never from tool arguments. Missing old
// metadata stays explicitly unknown; restoring it cannot invent a native ID.
func executionOriginForCaller(caller *taskCaller) executionOrigin {
	origin := executionOrigin{Source: "unknown_legacy_or_operator", NativeSessionStatus: "not_recorded"}
	if caller == nil {
		return origin
	}
	origin.ClientID, origin.Subject = caller.ClientID, caller.Subject
	origin.ProfileID, origin.ProfileVersion = caller.ProfileID, caller.ProfileVersion
	if saved := caller.CallerOrigin; saved != nil {
		if saved.Source == "authenticated_mcp" {
			origin.Source = saved.Source
			origin.ConnectionID, origin.ConnectionName, origin.ProfileName = saved.ConnectionID, saved.ConnectionName, saved.ProfileName
		}
		origin.NativeHarnessHint = executionHarnessHint(saved.NativeHarnessHint)
		origin.NativeSessionHint = executionNativeSessionHint(saved.NativeSessionHint)
		origin.NativeSessionStatus = "not_supplied"
		if origin.NativeSessionHint != "" {
			origin.NativeSessionStatus = "client_declared"
		}
		if executionOriginHash.MatchString(saved.MCPSessionHash) {
			origin.MCPSessionHash = saved.MCPSessionHash
		}
		origin.setCallerChat(parseCallerChat(callerChat{Client: saved.CallerClient, Session: saved.CallerSession, Account: saved.CallerAccount}.wire()))
	}
	return origin
}
