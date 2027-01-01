//go:build windows

package shell

import (
	"fmt"
	"os/exec"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/osuser"
)

func setProcessGroup(cmd *exec.Cmd) {}

func killProcessGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
}

// asOrdinary takes the rights of an administrator away from a command, while
// the owner wants to be asked for them. Windows has no sudo: the client itself
// starts the command as the user who is signed in.
func asOrdinary(cmd *exec.Cmd, req Request) (string, error) {
	target, _ := targetRunUser(req)
	if req.Sudo == "" || target == "root" || !osuser.Privileged() {
		return "", nil
	}
	if target != req.DefaultUser || target == "" {
		return "", fmt.Errorf("on Windows run_as_user is \"root\" or empty, not %q", target)
	}
	account, err := osuser.Lookup(target)
	if err != nil {
		return "", err
	}
	if err := osuser.Prepare(cmd, account); err != nil {
		return "", fmt.Errorf("start as %s: %w", account.Name, err)
	}
	for name, value := range req.Env {
		cmd.Env = append(cmd.Env, name+"="+value)
	}
	return account.Name, nil
}
