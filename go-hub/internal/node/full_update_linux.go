//go:build linux

package node

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

const nativeUpdater = "/usr/local/lib/gptadmin/gptadmin_node_autoupdate.py"
const nativeUpdaterConfig = "/etc/gptadmin-node/autoupdate.json"
const nativeUpdateCheck = "/var/lib/gptadmin-node/autoupdate/last-check.json"
const nativeUpdateService = "gptadmin-node-autoupdate.service"

var nativeInstanceUnit = regexp.MustCompile(`^gptadmin-node@[A-Za-z0-9_-]{1,128}\.service$`)

// Only the actual systemd Node, not a shell task, dev process, canary,
// or user service, may update this host.
func isNativeNodeService(cgroup string) bool {
	for _, line := range strings.Split(cgroup, "\n") {
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 {
			continue
		}
		path := strings.TrimPrefix(parts[2], "/system.slice/")
		if path == parts[2] {
			continue
		}
		// The node moves itself into this leaf of its unit, see internal/nodebudget.
		path = strings.TrimSuffix(path, "/hub")
		// systemd creates a dedicated slice for templated Node instances.
		path = strings.TrimPrefix(path, `system-gptadmin\x2dnode.slice/`)
		if path == "gptadmin-hub.service" || nativeInstanceUnit.MatchString(path) {
			return true
		}
	}
	return false
}

func protectedRootFile(path string, limit int64) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 || info.Size() > limit {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != 0 {
		return false
	}
	// Do not run a root-owned leaf through an untrusted or symlink parent.
	for parent := filepath.Dir(path); ; parent = filepath.Dir(parent) {
		p, err := os.Lstat(parent)
		if err != nil || !p.IsDir() || p.Mode().Perm()&0022 != 0 {
			return false
		}
		st, ok := p.Sys().(*syscall.Stat_t)
		if !ok || st.Uid != 0 {
			return false
		}
		if parent == "/" {
			break
		}
	}
	return true
}

func nativeUpdateJob() (updateJob, bool) {
	data, err := os.ReadFile("/proc/self/cgroup")
	if os.Geteuid() != 0 || err != nil || !isNativeNodeService(string(data)) {
		return updateJob{}, false
	}
	return updateJob{
		enabled: func() bool {
			return protectedRootFile(nativeUpdaterConfig, 65536) && protectedRootFile(nativeUpdater, 2<<20) &&
				updateEnabledIn(nativeUpdaterConfig)
		},
		running: func(ctx context.Context) (bool, bool, error) {
			state, err := systemCommand(ctx, "systemctl", "show", "--value", "-p", "ActiveState", nativeUpdateService)
			return state != "inactive" && state != "failed", state == "failed", err
		},
		start: func(ctx context.Context) error {
			_, err := systemCommand(ctx, "systemctl", "start", "--no-block", nativeUpdateService)
			return err
		},
		last:   func() (updateCheck, error) { return readUpdateCheck(nativeUpdateCheck) },
		retire: retireUpdateTimer,
	}, true
}

// REMOVE_AFTER(1280): 1279 and older had systemd start the updates.
func retireUpdateTimer(ctx context.Context) error {
	const timer = "/etc/systemd/system/gptadmin-node-autoupdate.timer"
	if _, err := os.Lstat(timer); os.IsNotExist(err) {
		return nil
	}
	if _, err := systemCommand(ctx, "systemctl", "disable", "--now", filepath.Base(timer)); err != nil {
		return err
	}
	if err := os.Remove(timer); err != nil {
		return err
	}
	_, err := systemCommand(ctx, "systemctl", "daemon-reload")
	return err
}
