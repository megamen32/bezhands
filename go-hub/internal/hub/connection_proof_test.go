package hub

import (
	"crypto/ed25519"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/megamen32/gptadmin/go-shellmcp/connectionrights"
)

func TestOnlyASignedStandbyRoleAsksForProofs(t *testing.T) {
	row := func(roles string) json.RawMessage { return json.RawMessage(`{"node_id":"n","roles":` + roles + `}`) }
	for roles, want := range map[string]bool{`["candidate"]`: false, `["relay"]`: false, `[]`: false, `["standby"]`: true} {
		roster := verifiedRoster{Nodes: []json.RawMessage{row(`["candidate"]`), row(roles)}}
		if rosterListsRole(roster, standbyRole) != want {
			t.Errorf("roles %s: want %v", roles, want)
		}
	}
	if new(Server).standbyListed() {
		t.Fatal("a Hub without a roster asks for proofs")
	}
}

func TestDigestsAreLiveCredentialsOfTheConnection(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	digests := connectionDigests(map[string]managedMCPToken{
		"permanent": {ID: "permanent", TokenKind: "durable", TokenDigest: "p"},
		"ended":     {ID: "ended", TokenKind: "durable", TokenDigest: "e", ExpiresAt: now.Unix()},
		"r1":        {ID: "r1", ClientID: "app", TokenKind: "oauth_refresh", TokenDigest: "older", IssuedAt: 1},
		"r2":        {ID: "r2", ClientID: "app", TokenKind: "oauth_refresh", TokenDigest: "newer", IssuedAt: 2},
		"r3":        {ID: "r3", ClientID: "app", TokenKind: "oauth_refresh", TokenDigest: "used", IssuedAt: 3, RevokedAt: 4},
		"r4":        {ID: "r4", ClientID: "app", OAuthBindingID: "second", TokenKind: "oauth_refresh", TokenDigest: "bound"},
	}, now)
	for subject, want := range map[connectionrights.Subject][]string{
		connectionrights.SubjectOf(connectionrights.KindToken, "permanent"): {"p"},
		connectionrights.SubjectOf(connectionrights.KindToken, "ended"):     nil,
		connectionrights.SubjectOf(connectionrights.KindOAuth, "app"):       {"newer", "older"},
		connectionrights.SubjectOf(connectionrights.KindOAuth, "second"):    {"bound"},
	} {
		if !slices.Equal(digests[subject], want) {
			t.Errorf("got %v, want %v", digests[subject], want)
		}
	}
}

// Every decision needs a proof once a standby serves, also the one of the Hub
// itself and of a connection without a stored credential.
func TestProvenDecisionsFollowTheCredential(t *testing.T) {
	signer, err := connectionrights.SigningKey("shared")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	app, bare := connectionrights.SubjectOf(connectionrights.KindOAuth, "app"), connectionrights.SubjectOf(connectionrights.KindOAuth, "bare")
	grants := map[connectionrights.Subject]connectionGrant{hubConnectionSubject: {machines: []string{"*"}}, app: {machines: []string{"a"}}, bare: {machines: []string{"a"}}}
	sign := func(prior connectionRecords, grants map[connectionrights.Subject]connectionGrant) connectionRecords {
		t.Helper()
		records, err := signConnectionGrants(signer, prior, grants, connectionRightsClock{generation: 1, now: now, ttl: time.Hour})
		if err != nil {
			t.Fatal(err)
		}
		return records
	}
	plain := sign(nil, grants)
	first := sign(plain, provenGrants(grants, map[connectionrights.Subject][]string{app: {"one"}, hubConnectionSubject: {"stolen"}}, "home"))
	second := sign(first, provenGrants(grants, map[connectionrights.Subject][]string{app: {"two"}}, "home"))
	for subject, record := range first {
		if connectionrights.NeedsProof(plain[subject]) || !connectionrights.NeedsProof(record) {
			t.Fatal("proofs do not follow the roster")
		}
		if record.Record.Version <= plain[subject].Record.Version {
			t.Fatal("a decision with a proof does not replace the former one")
		}
	}
	if !connectionrights.Proves(first[hubConnectionSubject], "home") || connectionrights.Proves(first[hubConnectionSubject], "stolen") || !connectionrights.Proves(first[bare], "home") {
		t.Fatal("work without a client is not bound to home")
	}
	if !connectionrights.Proves(second[app], "two") || connectionrights.Proves(second[app], "one") || !connectionrights.SameMachines(first[app], second[app]) {
		t.Fatal("a refreshed sign-in is not followed, or looks like changed rights")
	}
	if second[bare].Record.Version != first[bare].Record.Version {
		t.Fatal("an unchanged decision was signed again")
	}
}

func TestLeaderSignsItsOffers(t *testing.T) {
	signer, err := connectionrights.SigningKey("shared")
	if err != nil {
		t.Fatal(err)
	}
	for secret, signed := range map[string]bool{"shared": true, "": false} {
		s := new(Server)
		s.cfg.OAuthClientSecret = secret
		s.connectionRights.encoded = map[connectionrights.Subject]json.RawMessage{hubConnectionSubject: json.RawMessage(`{}`)}
		payload := map[string]any{}
		s.addConnectionRights(payload, &shellJob{ID: "job", Server: "machine"})
		signature, _ := payload[connectionrights.OfferField].(string)
		if connectionrights.VerifyOffer(signer.Public().(ed25519.PublicKey), "machine", "job", signature) != signed {
			t.Errorf("secret %q: signed = %v", secret, !signed)
		}
	}
}
