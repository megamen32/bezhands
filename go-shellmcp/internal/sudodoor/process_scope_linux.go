//go:build linux

package sudodoor

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

const commandScopePrefix = "bezhands-command-"

func inCommandScope(command *exec.Cmd) *exec.Cmd {
	runner, err := exec.LookPath("systemd-run")
	if err != nil || !systemdAvailable() {
		return command
	}
	unit := fmt.Sprintf("%s%d-%d.scope", commandScopePrefix, os.Getpid(), time.Now().UnixNano())
	// The scope keeps sudo descendants together even if they call setsid.
	command.Path = runner
	command.Args = append([]string{runner, "--scope", "--quiet", "--unit=" + unit, "--"}, command.Args...)
	return command
}

func scopeUnit(command *exec.Cmd) string {
	for _, argument := range command.Args {
		if strings.HasPrefix(argument, "--unit="+commandScopePrefix) {
			return strings.TrimPrefix(argument, "--unit=")
		}
	}
	return ""
}

func systemdAvailable() bool {
	return exec.Command("systemctl", "show", "--property=Version", "--value", "--no-pager").Run() == nil
}

// OrphanedCommandScopes lists only units created for command execution. It
// deliberately leaves their processes untouched for an operator to inspect.
func OrphanedCommandScopes() ([]string, error) {
	if !systemdAvailable() {
		return nil, nil
	}
	output, err := exec.Command("systemctl", "list-units", "--type=scope", "--state=running", "--no-legend", "--plain", commandScopePrefix+"*.scope").Output()
	if err != nil {
		return nil, err
	}
	var units []string
	for _, line := range strings.Split(string(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 0 && strings.HasPrefix(fields[0], commandScopePrefix) {
			units = append(units, fields[0])
		}
	}
	return units, nil
}
