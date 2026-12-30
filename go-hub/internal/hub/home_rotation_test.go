package hub

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/megamen32/gptadmin/go-shellmcp/connectionrights"
)

func TestHomeLeaderChange(t *testing.T) {
	first := membershipWriterNode(t, "first")
	second := membershipWriterNode(t, "second")
	refresh := func(s *Server, secret, previous string) connectionRightsBundle {
		s.cfg.OAuthClientSecret, s.cfg.PreviousSecret = secret, previous
		if _, err := s.refreshConnectionRights(false); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(s.cfg.ConfigDir, "connection-home.private")); !os.IsNotExist(err) {
			t.Fatal("unexpected private file", err)
		}
		bundle, _ := s.connectionRights.current()
		if bundle.Key == "" {
			t.Fatal("missing signer")
		}
		return bundle
	}
	a := refresh(first, "first fixture secret", "")
	if err := second.acceptConnectionRights(a, true); err != nil {
		t.Fatal(err)
	}
	poll := func(pin string) string {
		w := httptest.NewRecorder()
		second.mu.Lock()
		defer second.mu.Unlock()
		second.offerHomeKey(w, httptest.NewRequest("GET", "/queue/test?home_key="+pin, nil), "test")
		return w.Header().Get(connectionrights.RotationHeader)
	}
	b := refresh(second, "second fixture secret", "")
	if poll(a.Key) != "" || !second.homeKeyBlocked["shell:test"] {
		t.Fatal("missing transition hidden")
	}
	if got := second.callShellTool("shell:test", "shell_exec", map[string]any{"command": "true"}, true, 0); got["executed"] != false || got["error"] != homeKeyProblem {
		t.Fatalf("expected immediate refusal: %v", got)
	}
	fixed := refresh(second, "second fixture secret", "first fixture secret")
	var chain []connectionrights.Transition
	if fixed.Revision == b.Revision || json.Unmarshal([]byte(poll(a.Key)), &chain) != nil || !connectionrights.HasPath(a.Key, b.Key, chain) || second.homeKeyBlocked["shell:test"] {
		t.Fatal("late confirmation failed")
	}
	if err := first.acceptConnectionRights(fixed, true); err != nil {
		t.Fatal(err)
	}
	c := refresh(first, "third fixture secret", "second fixture secret")
	if !connectionrights.HasPath(a.Key, c.Key, c.Transitions) {
		t.Fatal("leader lost inherited chain")
	}
	fork := refresh(second, "third fixture secret", "first fixture secret")
	again := refresh(second, "third fixture secret", "first fixture secret")
	if !connectionrights.HasPath(a.Key, c.Key, fork.Transitions) || len(again.Transitions) != 2 {
		t.Fatal("fork lost or duplicated", len(again.Transitions))
	}
	if !connectionrights.HasPath(a.Key, c.Key, []connectionrights.Transition{c.Transitions[1], c.Transitions[0]}) {
		t.Fatal("unordered path lost")
	}
}

func TestHomeFileProblem(t *testing.T) {
	s := membershipWriterNode(t, "writer")
	for _, body := range []string{`{"name":"test","home_key_unreadable":true}`, `{"name":"test"}`} {
		w := httptest.NewRecorder()
		s.heartbeat(w, httptest.NewRequest("POST", "/heartbeat", strings.NewReader(body)))
		if w.Code != 200 {
			t.Fatal(w.Code)
		}
		s.mu.Lock()
		agents := s.publicAgentsLocked(httptest.NewRequest("GET", "/", nil))
		s.mu.Unlock()
		found := false
		for _, a := range agents {
			if a.AgentID == "shell:test" {
				found = true
				problem := firstString(machineCard(a, "", true), "problem")
				if strings.Contains(problem, "connection-home.pub") != strings.Contains(body, "unreadable") {
					t.Fatal("wrong problem", problem)
				}
			}
		}
		if !found {
			t.Fatal("missing executor")
		}
	}
}
