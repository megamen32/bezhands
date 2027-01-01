package hub

import (
	"encoding/json"
	"testing"
)

// A member tells the leader when it last looked for a release and what went wrong.
func TestTheLeaderLearnsHowAMemberUpdates(t *testing.T) {
	s := New(Config{CtlToken: "compact-admin"})
	defer s.Close()
	seedMachineAgent(s, "shell:a", "physical-a", "fp-a", nowFloat(), true)
	s.mu.Lock()
	s.localExecutors = map[string]map[string]string{"shell:a": {"server_id": "physical-a", "fingerprint": "fp-a"}}
	meta := s.agents["shell:a"].Meta
	meta["self_repair_state"], meta["self_repair_problem"], meta["self_repair_checked_at"] = "failed", "HTTP 503", float64(1798560691)
	s.mu.Unlock()

	var sent map[string]any
	raw, _ := json.Marshal(executorMetaForWriter(s.memberLocalExecutorMeta(), 1280))
	if err := json.Unmarshal(raw, &sent); err != nil {
		t.Fatal(err)
	}
	learned, err := validateNodeExecutorMeta(sent)
	if err != nil {
		t.Fatalf("the leader refuses the heartbeat: %v", err)
	}
	if view := clientUpdateView(learned); view == nil || view["checked_at"] != 1798560691 || view["problem"] != "HTTP 503" {
		t.Fatalf("update report %v", view)
	}
	for key := range executorMetaForWriter(s.memberLocalExecutorMeta(), 1279) {
		if key == "self_repair_state" || key == "self_repair_problem" || key == "self_repair_checked_at" {
			t.Fatalf("a leader of 1279 refuses a heartbeat with %s", key)
		}
	}
}
