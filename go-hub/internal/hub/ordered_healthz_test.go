package hub

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

func TestOrderedHealthWithStalledObserver(t *testing.T) {
	s := ingressServer(t, &ingressMesh{coordinator: "a", roster: ingressRoster, firstStatusDelay: 1500 * time.Millisecond}, "a", 7)
	w := httptest.NewRecorder()
	start := time.Now()
	s.healthz(w, httptest.NewRequest("GET", "/healthz", nil))
	var body struct {
		OK      bool                    `json:"ok"`
		Role    string                  `json:"role"`
		Ordered struct{ Writable bool } `json:"ordered"`
	}
	if elapsed := time.Since(start); elapsed >= time.Second || w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &body) != nil || !body.OK || body.Role != "reader" || body.Ordered.Writable {
		t.Fatalf("health must stay responsive and fenced without witnesses: %s %s", elapsed, w.Body.String())
	}
}

func TestOrderedHealthDuringTaskPersistence(t *testing.T) {
	s := &Server{ordered: &orderedControl{id: "fixture"}}
	s.mu.Lock()
	defer s.mu.Unlock()
	done := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		s.healthz(w, httptest.NewRequest("GET", "/healthz", nil))
		done <- w.Code
	}()
	select {
	case status := <-done:
		if status != 200 {
			t.Fatal(status)
		}
	case <-time.After(time.Second):
		t.Fatal("health waited for task persistence")
	}
}

// Ingress gateways and the native update admission identify a node through
// /healthz. An ordered node publishes its mesh mode, node and writer
// identity instead of a bare {"ok":true}.
func TestOrderedHealthzPublishesIdentity(t *testing.T) {
	cfg := FromEnv()
	cfg.MeshMode = "ordered"
	cfg.ConfigDir = t.TempDir()
	cfg.OrderedConfigFile = filepath.Join(cfg.ConfigDir, "missing-ordered.json")
	cfg.AuthMode = "writer"
	s := New(cfg)
	if err := s.startOrdered(context.Background()); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.healthz(w, httptest.NewRequest("GET", "/healthz", nil))
	if w.Code != 200 {
		t.Fatalf("status %d", w.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["ok"] != true || body["mesh_mode"] != "ordered" || body["role"] != "writer" ||
		body["node_id"] == "" || body["node_id"] == nil ||
		body["writer_id"] != body["node_id"] {
		t.Fatalf("ordered healthz identity missing: %s", w.Body.String())
	}

	cfg.AuthMode = "reader"
	r := New(cfg)
	if err := r.startOrdered(context.Background()); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	r.healthz(w, httptest.NewRequest("GET", "/healthz", nil))
	body = nil
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if body["role"] != "reader" || body["mesh_mode"] != "ordered" {
		t.Fatalf("ordered reader healthz: %s", w.Body.String())
	}
}
