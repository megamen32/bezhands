package executorcutover

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

var (
	errRetired  = errors.New("ordered authority has been retired in this release: prepare an independent executor and move the public address; run the previous release for unconverted nodes")
	errRetained = errors.New("retained ordered authority: prepare independent Node state and reauthorize clients; do not disable mesh on the old state")
)

func retiredMode(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "ordered", "raft":
		return true
	}
	return false
}

// Check is a read-only preflight shared by the runtime and native installer.
// A saved ordered authority must never become an independent authority.
func Check(mode, configDir, orderedPath string) error {
	if retiredMode(mode) {
		return errRetired
	}
	for _, path := range []string{
		orderedPath,
		filepath.Join(configDir, "ordered.json"),
		filepath.Join(configDir, "ordered-mesh"),
		filepath.Join(configDir, "ordered-control.json"),
	} {
		if path == "" {
			continue
		}
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			if err != nil {
				return fmt.Errorf("check retained ordered state: %w", err)
			}
			return errRetained
		}
	}
	path := filepath.Join(configDir, "auth-continuity", "state.json")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("check retained authority snapshot: %w", err)
	}
	if !info.Mode().IsRegular() {
		return errors.New("retained authority snapshot is not a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open retained authority snapshot: %w", err)
	}
	defer f.Close()
	const limit = 4096
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return fmt.Errorf("read retained authority snapshot: %w", err)
	}
	if len(data) > limit {
		return errors.New("retained authority snapshot exceeds size limit")
	}
	if retained, err := orderedSnapshot(data); err != nil {
		return fmt.Errorf("check retained authority snapshot: %w", err)
	} else if retained {
		return errRetained
	}
	return nil
}

func orderedSnapshot(data []byte) (bool, error) {
	var state struct {
		ControlSource string `json:"control_source"`
		TakenOver     bool   `json:"taken_over"`
	}
	err := json.Unmarshal(data, &state)
	return state.ControlSource != "" || state.TakenOver, err
}
