package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// REMOVE_AFTER(1281): remove old unit names and alias migration after Linux
// installations use the BezHands unit names.
var legacyServiceNames = map[string]string{
	hubUnit: "gptadmin-hub.service", shellmcpUnit: "shellmcp.service",
	updateUnit: "gptadmin-auto-update.service", timerUnit: "gptadmin-auto-update.timer",
	scheduled: "gptadmin-scheduled-update.service",
}

func (l layout) legacyUnitFile(unit string) (bool, error) {
	old := legacyServiceNames[unit]
	path := filepath.Join(l.unitDir(), old)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if info.Mode().IsRegular() {
		return true, nil
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(path)
		if err != nil {
			return false, err
		}
		if target == unit {
			return false, nil
		}
	}
	return false, fmt.Errorf("will not replace unexpected legacy unit path %s", old)
}

// writeServiceAliases leaves one systemd unit, with the old name resolving to
// it for status, logs and previous updater calls. Do not alias an absent timer.
func (l layout) writeServiceAliases(units map[string]string) error {
	for current, old := range legacyServiceNames {
		path := filepath.Join(l.unitDir(), old)
		_, installed := units[current]
		if !installed && current != timerUnit {
			continue
		}
		if _, err := l.legacyUnitFile(current); err != nil {
			return err
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if installed {
			if err := os.Symlink(current, path); err != nil {
				return err
			}
		}
	}
	return nil
}

func (l layout) installedRoleUnit(role string) string {
	name := roleUnit(role)
	if _, err := os.Lstat(filepath.Join(l.unitDir(), name)); errors.Is(err, os.ErrNotExist) {
		if legacy, err := l.legacyUnitFile(name); err == nil && legacy {
			return legacyServiceNames[name]
		}
	}
	return name
}
