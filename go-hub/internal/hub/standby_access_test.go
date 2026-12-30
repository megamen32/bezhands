package hub

import (
	"testing"
	"time"
)

// The standby remembers who signed in and keeps it across a restart, without
// writing on every request.
func TestStandbyRemembersSignIns(t *testing.T) {
	s, _, clock := spareNode(t)
	first := *clock
	for range 3 {
		if _, err := s.verifyStandbyBearer(standbyToken); err != nil {
			t.Fatal(err)
		}
		*clock = clock.Add(time.Second)
	}
	restarted := New(Config{ConfigDir: s.cfg.ConfigDir})
	report := restarted.standbySignIns()
	if len(report) != 1 || report["outside"].First != first.Unix() {
		t.Fatalf("sign-ins after a restart: %v", report)
	}
	if len(auditNamed(t, s, "standby_access")) != 0 {
		t.Fatal("the journal of the standby is not the owner's journal")
	}
}

// When home is back, the next pull of the standby brings its sign-ins to the
// leader's security journal, once.
func TestStandbySignInsReachTheOwnerWhenHomeReturns(t *testing.T) {
	writer, member, _, _ := signedConnectionNodes(t)
	deliveryRoster(t, writer, member)
	signedIn := time.Now().Add(-time.Hour).Truncate(time.Second)
	member.noteStandbySignIn("outside", signedIn)
	member.pullStandby()
	member.pullStandby()
	events := auditNamed(t, writer, "standby_access")
	if len(events) != 1 || events[0]["client_id"] != "outside" || events[0]["standby"] == "" ||
		events[0]["first_seen"] != signedIn.UTC().Format(time.RFC3339) {
		t.Fatalf("owner journal: %v", events)
	}
	if len(auditPage(t, writer, "security=1")) != 1 {
		t.Fatal("standby sign-in is not in the owner security view")
	}
	if left := member.standbySignIns(); len(left) != 0 {
		t.Fatalf("delivered sign-ins are still pending: %v", left)
	}
	// A leader that does not confirm keeps them on the standby.
	member.noteStandbySignIn("later", time.Now())
	writer.membership.Nodes[member.nodeIdentity.NodeID].OrderedNodeID = "absent"
	member.pullStandby()
	if len(member.standbySignIns()) != 1 {
		t.Fatal("unconfirmed sign-ins were dropped")
	}
}
