package hub

import (
	"log"
	"net/url"

	"github.com/megamen32/gptadmin/go-shellmcp/connectionrights"
)

// Every server that can lead signs sign-ins with a key derived from the secret
// they are meant to share. One with another secret works well until it leads:
// then every connection loses its sign-in, and again when the role goes back.
// So each names its key to the coordinator while it only follows.
const (
	troubleSigning = "signing" // it would sign with another key than the coordinator
	otherSigner    = "this server signs sign-ins with another key than the coordinator, so connected clients lose their sign-in when it takes the lead; give it the coordinator's OAUTH_CLIENT_SECRET"
	otherSignerRU  = "У сервера другой ключ подписи входов. Если он станет ведущим, подключённые программы потеряют вход. Задайте ему тот же OAUTH_CLIENT_SECRET, что у ведущего."
)

// ownSignerID is the public label of the key this node would sign with. It is
// empty on a node that cannot lead: its own secret is nobody's concern.
func (s *Server) ownSignerID() string {
	roster, ok := s.deliveryRoster()
	if !ok || !roster.nodes[s.ordered.id].candidate() {
		return ""
	}
	key, err := connectionrights.DecodeKey(s.ownConnectionRightsKey())
	if err != nil {
		return ""
	}
	return connectionrights.KeyID(key)
}

// signerQuery adds the label to a request that the node makes anyway. A
// coordinator of the previous version ignores it.
func (s *Server) signerQuery() string {
	if id := s.ownSignerID(); id != "" {
		return "&signer=" + url.QueryEscape(id)
	}
	return ""
}

// noteSigner compares the label a member stated with the coordinator's own.
func (s *Server) noteSigner(target, signer string) {
	own := s.ownSignerID()
	if signer == "" || own == "" || signer == own {
		s.memberTroubles.clear(target, troubleSigning)
		return
	}
	if s.memberTroubles.note(target, troubleSigning, otherSigner, 0, s.now()) {
		log.Printf("%s: %s", target, otherSigner)
	}
}

// showSigner explains it in the machine list. The machine itself works, so
// unlike a refusal this does not change its state.
func (s *Server) showSigner(row map[string]any, target string) {
	if row["status_reason"] == "" && s.memberTroubles.lasts(target, troubleSigning, s.now()) {
		row["status_reason"] = otherSignerRU
	}
}
