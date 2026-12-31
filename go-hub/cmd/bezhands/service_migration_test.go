package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpgradeFromLegacyServiceNames(t *testing.T) {
	for _, outcome := range []string{"commit", "rollback"} {
		t.Run(outcome, func(t *testing.T) {
			f := newFixture(t)
			const (
				full     = "bezhands-full.service"
				timer    = "bezhands-update.timer"
				oldFull  = "gptadmin-hub.service"
				oldTimer = "gptadmin-auto-update.timer"
			)
			server := healthServer(t)
			port := portOf(server)
			pkg := f.bundle("full.tar.gz", map[string]string{"bin/gptadmin-node": "\x7fELFnode"})
			f.publish(1281, pkg)
			unitDir := filepath.Join(f.home, ".config", "systemd", "user")
			f.executable(filepath.Join(unitDir, oldFull), "[Service]\nExecStart=/legacy/full\n")
			f.executable(filepath.Join(unitDir, oldTimer), "[Timer]\nUnit=gptadmin-scheduled-update.service\n")
			f.executable(filepath.Join(f.config, "gptadmin.env"), "INSTALL_HUB=true\nINSTALL_SHELLMCP=false\nHUB_PORT="+port+"\n")
			if outcome == "rollback" {
				server.Close()
			}
			code, out, errOut := f.bezhands("", "update", "--pkg-hub", pkg)
			calls := f.calls()
			inOrder := func(commands ...string) {
				t.Helper()
				tail := calls
				for _, command := range commands {
					pos := strings.Index(tail, command+"\n")
					if pos < 0 {
						t.Fatalf("missing ordered command %q:\n%s", command, calls)
					}
					tail = tail[pos+len(command)+1:]
				}
			}
			if outcome == "rollback" {
				f.expect(code, out, errOut, 1, "health check failed")
				inOrder("stop "+oldTimer, "stop "+oldFull, "restart "+full, "stop "+full, "start "+oldFull, "start "+oldTimer)
				if got := f.read(filepath.Join(unitDir, oldFull)); !strings.Contains(got, "ExecStart=/legacy/full") {
					t.Fatalf("legacy role was not restored: %q", got)
				}
				if _, err := os.Lstat(filepath.Join(unitDir, full)); !os.IsNotExist(err) {
					t.Fatalf("failed candidate unit was not removed: %v", err)
				}
				return
			}
			f.expect(code, out, errOut, 0)
			inOrder("stop "+oldTimer, "stop "+oldFull, "restart "+full, "enable --now "+timer)
			for old, current := range map[string]string{oldFull: full, oldTimer: timer} {
				if got, err := os.Readlink(filepath.Join(unitDir, old)); err != nil || got != current {
					t.Errorf("%s must alias %s, got %q (%v)", old, current, got, err)
				}
			}
		})
	}
}
