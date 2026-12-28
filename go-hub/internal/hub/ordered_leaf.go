package hub

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"

	meshcore "github.com/megamen32/mesh-core/bindings/go"
)

const LeafService = "bezhands-executor"

// StartOrderedLeaf runs before opening a Hub listener or loading its stores.
// Only the pinned roster decides whether the local executor runs alone.
func StartOrderedLeaf(ctx context.Context, cfg Config) (string, error) {
	if cfg.MeshMode != "ordered" {
		return "", nil
	}
	s := &Server{cfg: cfg}
	var c orderedConfig
	invitation := strings.TrimSpace(os.Getenv("GPTADMIN_ORDERED_INVITATION"))
	raw, err := os.ReadFile(cfg.OrderedConfigFile)
	if errors.Is(err, os.ErrNotExist) {
		if invitation == "" {
			return "", nil
		}
		c, err = s.bootstrapOrdered(ctx)
	} else if err == nil {
		err = json.Unmarshal(raw, &c)
	}
	if err != nil {
		return "", err
	}
	if c.ObserverConfig == "" {
		return "", nil
	}
	f, err := orderedRosterFiles(c)
	if err != nil {
		return "", err
	}
	if invitation != "" {
		if err = f.installInvitation(ctx, invitation, ""); err != nil {
			return "", err
		}
	}
	data, err := os.ReadFile(f.Path)
	if err != nil {
		return "", err
	}
	r, err := f.accept(ctx, data, false, "")
	if err != nil {
		return "", err
	}
	if !r.nodes[c.NodeID].leaf() {
		return "", nil
	}
	control := &orderedControl{id: c.NodeID}
	if err = bindOrderedRoster(ctx, control, c); err != nil {
		return "", err
	}
	if c.MeshSocket == "" {
		return "", errors.New("leaf requires meshd")
	}
	if _, err = meshExecutable("meshd"); err != nil {
		return "", err
	}
	for _, name := range []string{"domain.key", "successor.key"} {
		if _, err = os.Lstat(filepath.Join(filepath.Dir(f.Path), name)); !errors.Is(err, os.ErrNotExist) {
			return "", errors.New("leaf requires an installation without a roster signing key")
		}
	}
	raw, err = os.ReadFile(c.ObserverConfig)
	if err != nil {
		return "", err
	}
	var daemon map[string]any
	if err = toml.Unmarshal(raw, &daemon); err != nil {
		return "", err
	}
	daemon["services"] = map[string]string{LeafService: filepath.Join(cfg.ConfigDir, "direct-mcp", "service.sock")}
	raw, err = toml.Marshal(daemon)
	if err != nil {
		return "", err
	}
	c.ObserverConfig = filepath.Join(filepath.Dir(c.ObserverConfig), "leaf.toml")
	if err = writeSecretFileAtomic(c.ObserverConfig, raw); err != nil {
		return "", err
	}
	if control.mesh, err = meshcore.New(c.MeshSocket); err != nil {
		return "", err
	}
	s.ordered = control
	s.superviseOrdered(ctx, c)
	// Candidates renew the signed list twice a day and revoke members in it.
	go s.followRosterMesh(ctx)
	return c.MeshSocket, nil
}
