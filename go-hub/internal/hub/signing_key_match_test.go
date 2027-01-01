package hub

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestServerWithAnotherSigningKeyIsNamedBeforeItLeads(t *testing.T) {
	writer, member, _, _ := signedConnectionNodes(t)
	deliveryRoster(t, writer, member)
	roster, _ := member.deliveryRoster()
	roster.Expires, roster.MaxStaleness = roster.Issued+1<<20, 1<<20
	for _, s := range []*Server{writer, member} {
		s.ordered.signedRoster = func() (verifiedRoster, error) { return roster, nil }
	}
	now := time.Now()
	writer.cfg.Now = func() time.Time { return now }
	const target = "shell:member-a"
	// Twelve minutes of ordinary heartbeats.
	follow := func(secret string, roles ...string) string {
		member.cfg.OAuthClientSecret = secret
		roster.nodes["member-a"] = rosterNode{ID: "member-a", Roles: roles}
		for range 13 {
			member.pullConnectionRights(http.DefaultClient, member.nodeIdentity.WriterURL, false)
			now = now.Add(time.Minute)
		}
		return writer.memberTroubles.text(target, now)
	}
	if got := follow(writer.cfg.OAuthClientSecret, "candidate"); got != "" {
		t.Fatalf("the same key is a trouble: %q", got)
	}
	got := follow("another fixture secret", "candidate")
	if !strings.Contains(got, "another key than the coordinator") || strings.Contains(got, "fixture secret") {
		t.Fatalf("another key is not named: %q", got)
	}
	row := map[string]any{"status": "online", "status_reason": ""}
	writer.memberTroubles.showRefusal(row, target, now)
	writer.showSigner(row, target)
	if row["status"] != "online" || row["status_reason"] != otherSignerRU {
		t.Fatalf("machine list: %v", row)
	}
	if got := follow("another fixture secret", "leaf"); got != "" {
		t.Fatalf("a node that cannot lead is blamed: %q", got)
	}
	if follow("another fixture secret", "candidate") == "" || follow(writer.cfg.OAuthClientSecret, "candidate") != "" {
		t.Fatal("the repaired server is still named")
	}
}
