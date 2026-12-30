package node

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const macUpdateLabel = "com.gptadmin.node.autoupdate"

// The installer gives its LaunchAgent the folder of this Full. Another process
// that merely runs the same program has no such folder and updates nothing.
func nativeUpdateJob() (updateJob, bool) {
	root, home := os.Getenv("GPTADMIN_ROOT"), os.Getenv("HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	agent := filepath.Join(home, "Library/LaunchAgents", macUpdateLabel+".plist")
	if root == "" || !filepath.IsAbs(agent) {
		return updateJob{}, false
	}
	domain := "gui/" + strconv.Itoa(os.Getuid())
	target := domain + "/" + macUpdateLabel
	return updateJob{
		enabled: func() bool {
			_, err := os.Stat(agent)
			return err == nil && updateEnabledIn(filepath.Join(root, "autoupdate.json"))
		},
		running: func(ctx context.Context) (bool, bool, error) {
			// launchctl fails for a job that is not loaded; such a job does not run.
			text, _ := systemCommand(ctx, "/bin/launchctl", "print", target)
			return strings.Contains(text, "state = running"), !strings.Contains(text, "last exit code = 0"), nil
		},
		start: func(ctx context.Context) error {
			if _, err := systemCommand(ctx, "/bin/launchctl", "print", target); err != nil {
				// RunAtLoad starts the check together with the job.
				_, err = systemCommand(ctx, "/bin/launchctl", "bootstrap", domain, agent)
				return err
			}
			_, err := systemCommand(ctx, "/bin/launchctl", "kickstart", target)
			return err
		},
		last: func() (updateCheck, error) { return readUpdateCheck(filepath.Join(root, "last-check.json")) },
		retire: func(ctx context.Context) error {
			return retireUpdateInterval(ctx, agent, domain, target)
		},
	}, true
}

// REMOVE_AFTER(1280): 1279 and older had launchd start the updates every ten
// minutes. The loaded job keeps its settings until it is loaded again. What
// stays for launchd is a check that exits with an error: an install that broke off
// has left this program unloaded, and then only launchd can start the next one.
func retireUpdateInterval(ctx context.Context, agent, domain, target string) error {
	const plutil = "/usr/bin/plutil"
	if _, err := systemCommand(ctx, plutil, "-extract", "StartInterval", "raw", agent); err != nil {
		return nil
	}
	for _, change := range [][]string{
		{"-replace", "KeepAlive", "-json", `{"SuccessfulExit":false}`},
		{"-remove", "StartInterval"},
	} {
		if _, err := systemCommand(ctx, append(append([]string{plutil}, change...), agent)...); err != nil {
			return err
		}
	}
	if _, err := systemCommand(ctx, "/bin/launchctl", "bootout", target); err != nil {
		return err
	}
	_, err := systemCommand(ctx, "/bin/launchctl", "bootstrap", domain, agent)
	return err
}
