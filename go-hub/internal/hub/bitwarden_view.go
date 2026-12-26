package hub

import (
	"context"
	"net/http"
)

// bitwardenView stands for the part of the shared vault that comes from the
// Bitwarden folder. No record is ever stored under it. The owner's own chat
// (owner role, so no profile limits it) gets this view and not the whole shared vault: the
// owner allowed every agent the passwords of that folder, nothing more.
const bitwardenView = "view:bitwarden"

// ownerChat tells whether the request comes from a chat signed in with the
// owner role, and which secret set was chosen for that connection. It is taken
// from the registration, never from the token's own claims.
type ownerChat struct {
	Is        bool
	SecretSet string
}

type ownerChatKey struct{}

func withOwnerChat(r *http.Request, chat ownerChat) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), ownerChatKey{}, chat))
}

func ownerChatOf(r *http.Request) ownerChat {
	chat, _ := r.Context().Value(ownerChatKey{}).(ownerChat)
	return chat
}

// ownerChatVaults lists what a full connection without a profile sees. A
// secret set chosen for the connection may only narrow the view.
func ownerChatVaults(legacy string, chat ownerChat) []string {
	if chat.Is && (chat.SecretSet == "" || chat.SecretSet == "shared") {
		return []string{legacy, bitwardenView}
	}
	return []string{legacy}
}

// visibleRecord is the one rule for reading a record: its namespace, or the
// Bitwarden view for a shared record that came from the folder.
func visibleRecord(owners []string, sets map[string]string, r persistedSecretRequest) bool {
	if visibleNamespace(owners, sets, r.OwnerFingerprint) {
		return true
	}
	return r.OwnerFingerprint == sharedVault && r.External != "" && containsString(owners, bitwardenView)
}
