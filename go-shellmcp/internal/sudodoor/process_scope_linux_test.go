//go:build linux

package sudodoor

import (
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestOrphanedCommandScopesReportsOwnedScopesWithoutStoppingThem(t *testing.T) {
	if !systemdAvailable() {
		t.Skip("needs a systemd manager")
	}
	command := inCommandScope(exec.Command("sleep", "30"))
	unit := scopeUnit(command)
	if unit == "" {
		t.Fatal("command was not placed in its systemd scope")
	}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = exec.Command("systemctl", "kill", "--signal=KILL", unit).Run()
		_ = command.Wait()
	})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		units, err := OrphanedCommandScopes()
		if err != nil {
			t.Fatal(err)
		}
		for _, found := range units {
			if found == unit {
				if command.ProcessState != nil {
					t.Fatal("scope process ended during read-only discovery")
				}
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	units, _ := OrphanedCommandScopes()
	t.Fatalf("active command scope %q was not reported; got %s", unit, strings.Join(units, ", "))
}
