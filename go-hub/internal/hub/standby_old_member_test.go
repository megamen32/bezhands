package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// oldMemberRoster signs a roster with the given nodes. The member keeps the
// record it got from a 1278 writer: no ordered_node_id, and a node_id that is
// not a roster key.
func oldMemberRoster(t *testing.T, writer, member *Server, nodes map[string]string) {
	t.Helper()
	now := time.Now().Unix()
	r := verifiedRoster{Domain: "fixture", Serial: 1, Issued: now - 1, Expires: now + 600, MaxStaleness: 600,
		members: map[string]bool{}, nodes: map[string]rosterNode{}}
	ids := []string{"writer-node", "member-a"} // the mesh runs only these two
	for id, role := range nodes {
		r.nodes[id] = rosterNode{ID: id, Roles: []string{role}}
		if role == "candidate" {
			r.members[id] = true
		}
		r.Nodes = append(r.Nodes, json.RawMessage(fmt.Sprintf(`{"node_id":%q,"roles":[%q]}`, id, role)))
	}
	mesh := &ingressMesh{coordinator: "writer-node", roster: ids}
	for id, s := range map[string]*Server{"writer-node": writer, "member-a": member} {
		s.ordered = ingressServer(t, mesh, id, 1).ordered
		s.ordered.OrderedLwwStore = newExchangeNode(t, id).store
		s.ordered.signedRoster = func() (verifiedRoster, error) { return r, nil }
	}
}

func heartbeatAuth(s *Server, key string) *nodeMember {
	r := httptest.NewRequest(http.MethodPost, "/admin/api/nodes/heartbeat", nil)
	r.Header.Set("Authorization", "Bearer "+key)
	return s.nodeMemberAuth(r)
}

func TestOldMemberWithoutOrderedIDGetsRights(t *testing.T) {
	writer, member, _, key := signedConnectionNodes(t)
	oldMemberRoster(t, writer, member, map[string]string{"writer-node": "candidate", "member-a": "candidate"})
	if id := writer.membership.Nodes[member.nodeIdentity.NodeID].OrderedNodeID; id != "" {
		t.Fatalf("fixture must be an old member, got %q", id)
	}
	got := membershipHTTP(writer, http.MethodGet, connectionRightsPath, key, nil)
	var bundle connectionRightsBundle
	if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &bundle) != nil || bundle.Revision == "" || bundle.Profiles != nil {
		t.Fatalf("old member rights: %d %s", got.Code, got.Body.String())
	}
}

func TestOldMemberHeartbeatWithStandbyListed(t *testing.T) {
	writer, member, _, key := signedConnectionNodes(t)
	oldMemberRoster(t, writer, member, map[string]string{"writer-node": "candidate", "member-a": "candidate", "spare-node": standbyRole})
	if !writer.standbyListed() {
		t.Fatal("fixture must list a standby")
	}
	if heartbeatAuth(writer, key) == nil {
		t.Fatal("old member lost heartbeat once a standby joined the roster")
	}
	if got := membershipHTTP(writer, http.MethodGet, connectionRightsPath, key, nil); got.Code != 200 {
		t.Fatalf("old member rights with standby: %d %s", got.Code, got.Body.String())
	}
}

// A member the signed roster lists as standby never gets the full copy: no
// control snapshot, no member routes, and only the standby view of the rights.
func TestStandbyNeverGetsFullCopy(t *testing.T) {
	writer, member, _, key := signedConnectionNodes(t)
	nodeID := member.nodeIdentity.NodeID
	cases := []struct {
		name, orderedID, role, rosterKey string
	}{
		{"ordered id, standby role", "member-a", standbyRole, "member-a"},
		{"ordered id, candidate role", "member-a", "candidate", "member-a"},
		{"ordered id, no role", "member-a", "", "member-a"},
		{"no ordered id, standby role", "", standbyRole, "member-a"},
		{"no ordered id, node id listed", "", "", nodeID},
		{"no ordered id, candidate, node id listed", "", "candidate", nodeID},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			oldMemberRoster(t, writer, member, map[string]string{"writer-node": "candidate", c.rosterKey: standbyRole})
			record := writer.membership.Nodes[nodeID]
			record.OrderedNodeID, record.OrderedRole = c.orderedID, c.role
			if got := membershipHTTP(writer, http.MethodGet, "/admin/api/nodes/control-snapshot", key, nil); got.Code == 200 {
				t.Fatal("standby downloaded the full snapshot")
			}
			if heartbeatAuth(writer, key) != nil {
				t.Fatal("standby passed member authentication")
			}
			got := membershipHTTP(writer, http.MethodGet, connectionRightsPath, key, nil)
			var bundle connectionRightsBundle
			if got.Code == 200 && (json.Unmarshal(got.Body.Bytes(), &bundle) != nil || bundle.Profiles == nil) {
				t.Fatalf("standby got the ordinary copy: %s", got.Body.String())
			}
		})
	}
}
