package hub

import (
	"cmp"
	"encoding/json"
	"slices"
	"time"

	"github.com/megamen32/gptadmin/go-shellmcp/connectionrights"
)

// standbyRole marks a node outside home in the signed roster. It serves
// commands while no node that can lead is reachable, and it has no signing key.
// From then on decisions carry credential commitments, see connectionrights.
const standbyRole = "standby"

func rosterListsRole(roster verifiedRoster, role string) bool {
	return slices.ContainsFunc(roster.Nodes, func(raw json.RawMessage) bool {
		var node struct {
			Roles []string `json:"roles"`
		}
		return json.Unmarshal(raw, &node) == nil && slices.Contains(node.Roles, role)
	})
}

func (s *Server) standbyListed() bool {
	if s.ordered == nil || s.ordered.signedRoster == nil {
		return false
	}
	roster, err := s.ordered.signedRoster()
	return err == nil && rosterListsRole(roster, standbyRole)
}

// connectionDigests lists the live long-term credentials of each connection,
// the newest first: a permanent token, or the refresh tokens of an application.
// Access tokens are absent, because a node without the key asks for a refresh.
func connectionDigests(tokens map[string]managedMCPToken, now time.Time) map[connectionrights.Subject][]string {
	live := map[connectionrights.Subject][]managedMCPToken{}
	for id, token := range tokens {
		if token.RevokedAt != 0 || token.TokenDigest == "" || token.ExpiresAt != 0 && token.ExpiresAt <= now.Unix() {
			continue
		}
		subject := connectionrights.SubjectOf(connectionrights.KindToken, id)
		if token.TokenKind == "oauth_refresh" {
			subject = connectionrights.SubjectOf(connectionrights.KindOAuth, cmp.Or(token.OAuthBindingID, token.ClientID))
		}
		live[subject] = append(live[subject], token)
	}
	digests := make(map[connectionrights.Subject][]string, len(live))
	for subject, records := range live {
		slices.SortFunc(records, func(a, b managedMCPToken) int {
			return cmp.Or(cmp.Compare(b.IssuedAt, a.IssuedAt), cmp.Compare(a.ID, b.ID))
		})
		for _, record := range records {
			digests[subject] = append(digests[subject], record.TokenDigest)
		}
	}
	return digests
}

// provenGrants binds every grant to something only its connection, or home, can
// show. A connection without a live credential gets the digest of home: it must
// not become usable without any proof.
func provenGrants(grants map[connectionrights.Subject]connectionGrant, digests map[connectionrights.Subject][]string, home string) map[connectionrights.Subject]connectionGrant {
	proven := make(map[connectionrights.Subject]connectionGrant, len(grants))
	for subject, grant := range grants {
		if grant.digests = digests[subject]; len(grant.digests) == 0 || subject == hubConnectionSubject {
			grant.digests = []string{home}
		}
		proven[subject] = grant
	}
	return proven
}
