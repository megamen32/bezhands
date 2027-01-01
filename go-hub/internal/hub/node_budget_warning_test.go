package hub

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestHealthzPublishesNodeBudgetWarning(t *testing.T) {
	s := New(Config{NodeBudgetWarning: "resource budget disabled for cgroup v1"})
	w := httptest.NewRecorder()
	s.healthz(w, httptest.NewRequest("GET", "/healthz", nil))

	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if w.Code != 200 || body["ok"] != true || body["node_budget_warning"] != "resource budget disabled for cgroup v1" {
		t.Fatalf("healthz warning missing: status=%d body=%s", w.Code, w.Body.String())
	}
}
