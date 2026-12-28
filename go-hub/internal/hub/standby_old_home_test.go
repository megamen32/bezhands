package hub

import (
	"testing"
	"time"
)

// Members enrolled before 1279 have no ordered_node_id, and their node_id is
// not a roster key. A spare node still refuses their machines at once.
func TestStandbyRefusesOldHomeMembers(t *testing.T) {
	s, _, _ := spareNode(t)
	s.membership.Nodes["old-candidate"] = &nodeMember{NodeID: "old-candidate", OrderedRole: "candidate", Name: "shell:old-home"}
	s.membership.Nodes["old-plain"] = &nodeMember{NodeID: "old-plain", Name: "shell:old-plain"}
	s.membership.Nodes["old-leaf"] = &nodeMember{NodeID: "old-leaf", OrderedRole: "leaf", Name: "shell:old-leaf"}
	for _, name := range []string{"old-home", "old-plain", "old-leaf", "outside-a"} {
		s.standbyVerifiers.Store(name, true) // the refusal must not depend on this
	}
	s.mu.Lock()
	for name, key := range map[string]deviceKey{"old-home": outsideKey, "old-plain": outsideKey, "old-leaf": leafKey, "outside-a": outsideKey} {
		s.agents["shell:"+name] = &Agent{AgentID: "shell:" + name, Kind: "virtual_shell", Status: "online",
			Meta: map[string]any{"server_id": key.id, "public_key": key.public, "fingerprint": key.fingerprint}}
	}
	s.mu.Unlock()
	r, err := standbyRequest(t, s, standbyToken)
	if err != nil {
		t.Fatal(err)
	}
	for name, refusal := range map[string]string{"old-home": standbyHomeMachine, "old-plain": standbyHomeUnknown} {
		got := s.callShellToolWithReceiptTargetForRequest(r, "shell:"+name, "", "shell_exec", map[string]any{"cmd": "true"}, true, time.Second, "", "", nil, nil)
		if got["code"] != standbyRefusalCode || got["error"] != refusal {
			t.Errorf("%s: %v", name, got)
		}
	}
	if got := s.standbyShellRefusal("old-leaf", false); got != "" {
		t.Errorf("a leaf cannot lead, so its machine is not home: %q", got)
	}
	if got := s.standbyShellRefusal("outside-a", false); got != "" {
		t.Errorf("an outside machine without a member record is refused: %q", got)
	}
}
