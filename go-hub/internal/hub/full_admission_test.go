package hub

import (
	"testing"
	"time"
)

func TestFullAdmissionDecision(t *testing.T) {
	now := time.Unix(100, 0)
	for _, tc := range []struct {
		name, action, fingerprint, after string
		approved, revoked, used, expired bool
	}{
		{name: "approve exact fingerprint", action: "approve", fingerprint: "key", after: "approved"},
		{name: "refuse another fingerprint", action: "approve", fingerprint: "other"},
		{name: "refuse repeat approval", action: "approve", fingerprint: "key", approved: true},
		{name: "refuse expired", action: "approve", fingerprint: "key", expired: true},
		{name: "refuse revoked", action: "approve", fingerprint: "key", revoked: true},
		{name: "revoke pending approval", action: "revoke", approved: true, after: "revoked"},
		{name: "cannot revoke consumed invitation", action: "revoke", approved: true, used: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expiry := now.Add(time.Second)
			if tc.expired {
				expiry = now
			}
			g := &nodeJoinGrant{Used: tc.used, ExpiresAt: expiry, Admission: &fullAdmission{
				ID: "request", NodeID: "device", Fingerprint: "key", Approved: tc.approved, Revoked: tc.revoked,
			}}
			next, ok := editFullAdmission(g, tc.action, tc.fingerprint, now)
			if g.Admission.Approved != tc.approved || g.Admission.Revoked != tc.revoked {
				t.Fatal("decision mutated the stored input")
			}
			if ok != (tc.after != "") || (ok && fullAdmissionStatus(next, now) != tc.after) {
				t.Fatalf("unexpected decision outcome: accepted=%v", ok)
			}
		})
	}
}
