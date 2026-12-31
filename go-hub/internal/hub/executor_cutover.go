package hub

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

var errRetainedOrderedAuthority = errors.New("retained ordered authority: prepare independent Node state and reauthorize clients; do not disable mesh on the old state")

// CheckStandaloneAuthority observes retained authority before a Hub or Node
// opens its listener or loads writable stores. Disabling mesh must not
// promote the ordered writer's last image into an independent writer.
func (cfg Config) CheckStandaloneAuthority() error {
	switch strings.ToLower(strings.TrimSpace(cfg.MeshMode)) {
	case "ordered", "raft":
		return errors.New("ordered authority has been retired in this release: prepare an independent executor and move the public address; run the previous release for unconverted nodes")
	}
	for _, path := range []string{
		cfg.OrderedConfigFile,
		filepath.Join(cfg.ConfigDir, "ordered.json"),
		filepath.Join(cfg.ConfigDir, "ordered-mesh"),
		filepath.Join(cfg.ConfigDir, "ordered-control.json"),
	} {
		if path == "" {
			continue
		}
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			if err != nil {
				return fmt.Errorf("check retained ordered state: %w", err)
			}
			return errRetainedOrderedAuthority
		}
	}
	// Protect snapshots restored separately from the other ordered files.
	path := filepath.Join(cfg.ConfigDir, "auth-continuity", "state.json")
	if err := regularAuthPath(path, true); err != nil {
		return fmt.Errorf("check retained authority snapshot: %w", err)
	}
	var state authSnapshotState
	if err := readAccessStateJSON(path, 4096, &state); err != nil {
		return fmt.Errorf("check retained authority snapshot: %w", err)
	}
	if state.ControlSource != "" || state.TakenOver {
		return errRetainedOrderedAuthority
	}
	return nil
}
