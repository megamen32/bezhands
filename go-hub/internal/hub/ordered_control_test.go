package hub

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRaftModeRefusesToStartAndSaysWhatToDo(t *testing.T) {
	t.Setenv("GPTADMIN_MESH_MODE", "raft")
	cfg := FromEnv()
	cfg.ConfigDir = t.TempDir()
	s := &Server{cfg: cfg}
	if err := s.startOrdered(context.Background()); err == nil || !strings.Contains(err.Error(), "GPTADMIN_MESH_MODE=ordered") || s.ordered != nil {
		t.Fatalf("a node on the removed mode started: %v", err)
	}
}

func TestFromEnvDoesNotJoinOrderedByDefault(t *testing.T) {
	t.Setenv("GPTADMIN_MESH_MODE", "")
	if got := FromEnv().MeshMode; got != "off" {
		t.Fatalf("default mesh mode = %q, want off", got)
	}
}

func TestOrderedModeStartsWithoutOptionalMeshConfig(t *testing.T) {
	cfg := FromEnv()
	cfg.MeshMode = "ordered"
	cfg.ConfigDir = t.TempDir()
	cfg.OrderedConfigFile = filepath.Join(cfg.ConfigDir, "missing-ordered.json")
	s := New(cfg)
	if err := s.startOrdered(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.ordered == nil || s.peerTLS != nil {
		t.Fatalf("standalone ordered startup did not stay local: ordered=%v tls=%v", s.ordered != nil, s.peerTLS != nil)
	}
}

func TestOrderedModeTreatsEmptyMeshConfigAsStandalone(t *testing.T) {
	root := t.TempDir()
	orderedConfig := filepath.Join(root, "ordered.json")
	if err := os.WriteFile(orderedConfig, []byte(`{"node_id":"local","peers":null,"status_file":""}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := FromEnv()
	cfg.MeshMode = "ordered"
	cfg.ConfigDir = root
	cfg.OrderedConfigFile = orderedConfig
	s := New(cfg)
	if err := s.startOrdered(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.ordered == nil || s.peerTLS != nil {
		t.Fatalf("empty ordered config did not stay standalone: ordered=%v tls=%v", s.ordered != nil, s.peerTLS != nil)
	}
}
