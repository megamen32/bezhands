package hub

import (
	"context"
	"encoding/json"
	"github.com/megamen32/gptadmin/go-hub/internal/hub/controlstore"
	"testing"
	"time"
)

func TestEntryNeverWitnessesWrite(t *testing.T) {
	for _, offline := range []bool{true, false} {
		mesh := &ingressMesh{coordinator: "b", roster: []string{"a", "b", "c", "entry"}, dead: map[string]bool{"a": offline, "c": true}}
		mesh.answer = func(peer string, body json.RawMessage) []byte {
			if peer == "entry" {
				t.Error("asked leaf to vote")
			}
			var req map[string]orderedWriteVote
			if json.Unmarshal(body, &req) != nil {
				return nil
			}
			return orderedJSON(orderedWriteAck{Node: peer, Vote: req[orderedVoteKey]})
		}
		s := ingressServer(t, mesh, "b", 7)
		if err := s.ordered.confirmWrite("rights"); (err != nil) != offline {
			t.Fatalf("second candidate offline=%v: %v", offline, err)
		}
	}
}

func TestEntryNeedsEveryCandidate(t *testing.T) {
	for _, old := range []string{"a", "c", ""} {
		mesh := &ingressMesh{coordinator: "b", roster: ingressRoster}
		mesh.answer = func(peer string, body json.RawMessage) []byte {
			if string(body) != `"ordered-roles-v1"` || peer == old {
				return nil
			}
			return orderedJSON(map[string]any{"roles": true, "node": peer, "serial": 1})
		}
		s := ingressServer(t, mesh, "b", 7)
		base := verifiedRoster{Serial: 1, members: map[string]bool{"a": true, "b": true, "c": true}}
		if err := s.ordered.requireRoleSupport(context.Background(), base); (err == nil) != (old == "") {
			t.Fatalf("1278 peer %q: %v", old, err)
		}
	}
}

func TestEntryElectorate(t *testing.T) {
	mesh := &ingressMesh{coordinator: "b", roster: []string{"a", "b", "c", "entry"}, dead: map[string]bool{"a": true}, observations: map[string]orderedObservation{"b": ingressWriter}}
	s := ingressServer(t, mesh, "c", 7)
	if admit(s, "/oauth/token").Code != 204 {
		t.Fatal("two of three candidates must suffice")
	}
	group, _, reason := s.ordered.liveElection(context.Background())
	if reason != "" || len(group.ids) != 3 {
		t.Fatalf("wrong electorate: %v %s", group.ids, reason)
	}
	var raw map[string]any
	if err := json.Unmarshal(mesh.signedView(), &raw); err != nil {
		t.Fatal(err)
	}
	raw["revoked_nodes"] = []string{}
	roster, err := decodeVerifiedRoster(orderedJSON(raw))
	if err != nil {
		t.Fatal(err)
	}
	state := roster.state("b", time.Now().Unix())
	if len(state.Members) != 3 || state.Accepts(controlstore.ControlRecord{NodeID: "entry", Namespace: "rights", RosterSerial: 1}) || !roster.state("entry", time.Now().Unix()).Limited {
		t.Fatal("leaf received control authority")
	}
}

// A leaf has no Hub to renew its list. Without a fresh one it stops accepting
// connections a day after it joined, and a revoked member stays trusted.
func TestEntryFollowsTheSignedListOnly(t *testing.T) {
	roster, err := decodeVerifiedRoster(orderedJSON(map[string]any{"domain_id": "qa", "format": "mesh-roster/2", "serial": 3,
		"issued_at": 1, "expires_at": 4102444800, "max_staleness": 4102444799, "revoked_nodes": []string{},
		"nodes": []map[string]any{{"node_id": "a", "roles": []string{"candidate"}}, {"node_id": "entry", "roles": []string{"leaf"}}}}))
	if err != nil {
		t.Fatal(err)
	}
	roster.envelope = []byte("signed")
	o := &orderedControl{id: "a", signedRoster: func() (verifiedRoster, error) { return roster, nil }}
	for peer, want := range map[string]string{"entry": "signed", "stranger": ""} {
		if got, _ := o.rosterReply(peer, 2); string(got) != want {
			t.Errorf("%s received %q, want %q", peer, got, want)
		}
	}
	if o.rosterPeer("entry") {
		t.Error("a leaf must reach nothing but the signed list")
	}
	if o.id = "entry"; rosterPollInterval(roster, o.id, time.Now().Unix()) == time.Second {
		t.Error("a leaf with a fresh list asks every second")
	}
	if got, ok := o.rosterReply("a", 2); ok || got != nil {
		t.Error("a leaf must not hand the list on")
	}
}
