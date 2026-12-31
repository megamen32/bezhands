package hub

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A refused invitation needs no writer, so it must stay 403 while the node is
// not the current ordered writer.
func TestFullAdmissionInvitationAnswerWithoutWriter(t *testing.T) {
	now := time.Unix(1000, 0)
	invitation := strings.Repeat("a", 64)
	for _, tc := range []struct {
		name    string
		used    bool
		noStore bool
		want    int
	}{
		{name: "used invitation is refused", used: true, want: http.StatusForbidden},
		{name: "unused invitation still needs the writer", want: http.StatusServiceUnavailable},
		{name: "without a membership store", noStore: true, want: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Server{}
			s.cfg.Now = func() time.Time { return now }
			if !tc.noStore {
				invite := &nodeJoinGrant{Name: "shell:invited", SecretHash: invitationIndexPrefix + hashNodeSecret(invitation),
					IssuedAt: now, ExpiresAt: now.Add(time.Minute), Used: tc.used, Admission: &fullAdmission{ID: "invite", Approved: true}}
				s.membership = &nodeMembershipState{Grants: map[string]*nodeJoinGrant{invite.SecretHash: invite}}
			}
			body, _ := json.Marshal(nodeJoinRequest{NodeID: strings.Repeat("d", 32), NodeKey: strings.Repeat("b", 64),
				Name: "shell:invited", OrderedNodeID: strings.Repeat("c", 64), OrderedRole: "candidate"})
			r := httptest.NewRequest(http.MethodPost, fullAdmissionPath, bytes.NewReader(body))
			r.Header.Set("Authorization", "Bearer "+invitation)
			w := httptest.NewRecorder()
			s.fullAdmissionHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("got %d, want %d: %s", w.Code, tc.want, w.Body.String())
			}
		})
	}
}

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
