package hub

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func adminMachinesWithMembershipFile(t *testing.T, nodes ...*nodeMember) (*Server, string, []byte) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "membership", "membership.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	state := nodeMembershipState{
		Schema: nodeMembershipSchema, Revision: 2, Epoch: 1, WriterID: "writer",
		UpdatedAt: time.Now().UTC(), Grants: map[string]*nodeJoinGrant{}, Nodes: map[string]*nodeMember{},
	}
	for _, node := range nodes {
		state.Nodes[node.NodeID] = node
	}
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, '\n')
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	s := New(Config{AuthMode: "writer", CtlToken: "compact-admin", ConfigDir: dir})
	// Pin the writer auth identity without adding an executor observation to
	// this fixture, which exercises rows from the membership file alone.
	s.localExecutors = map[string]map[string]string{"shell:writer": {"server_id": "writer"}}
	if err := s.InitializeAuthContinuity(); err != nil {
		t.Fatal(err)
	}
	return s, path, raw
}

func TestAdminMachinesSkipsRetiredDuplicateMembershipRows(t *testing.T) {
	now := time.Now().UTC()
	const name = "shell:shared"
	live := &nodeMember{
		NodeID: "live-member", KeyHash: hashNodeSecret("live-key"), Name: name,
		State: nodeStateReady, LastSeen: now, LeaseExpires: now.Add(time.Hour),
		LocalID: "first-coordinator", LocalFingerprint: "fp-live",
	}
	withoutKey := &nodeMember{NodeID: "first-coordinator", Name: name, State: nodeStateDisabled}
	withKey := &nodeMember{
		NodeID: "old-enrollment", KeyHash: hashNodeSecret("old-key"), Name: name,
		State: nodeStateDisabled, LocalFingerprint: "fp-old",
	}
	s, path, raw := adminMachinesWithMembershipFile(t, live, withoutKey, withKey)
	defer s.Close()
	out := adminMachinesHTTP(t, s)
	rows := machineRows(t, out)
	if len(rows) != 1 {
		t.Fatalf("retired duplicates shown as machines: %v", rows)
	}
	row := mapValue(rows[0])
	if row["primary_target"] != name || row["status"] != "online" || row["lifecycle"] != nodeStateReady {
		t.Fatalf("live machine missing or replaced by retired row: %v", row)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, after) {
		t.Fatal("membership file changed")
	}
}

func TestAdminMachinesKeepsOnlyDisabledMembershipRow(t *testing.T) {
	const name = "shell:retired"
	retired := &nodeMember{
		NodeID: "retired-member", KeyHash: hashNodeSecret("retired-key"), Name: name,
		State: nodeStateDisabled,
	}
	s, path, raw := adminMachinesWithMembershipFile(t, retired)
	defer s.Close()
	out := adminMachinesHTTP(t, s)
	rows := machineRows(t, out)
	if len(rows) != 1 {
		t.Fatalf("disabled machine without a live row disappeared: %v", rows)
	}
	row := mapValue(rows[0])
	if row["primary_target"] != name || row["status"] != "disabled" || row["lifecycle"] != nodeStateDisabled {
		t.Fatalf("disabled machine not listed for re-enable: %v", row)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, after) {
		t.Fatal("membership file changed")
	}
}
