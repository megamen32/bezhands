//go:build windows

package mcpclient

import (
	"errors"
	"os"
	"os/exec"
	"strings"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/osuser"
)

// applyStdioUser starts a child server as the user who is signed in. Of this
// process it keeps what its own settings name, not the rest of the environment.
func applyStdioUser(cmd *exec.Cmd, username string) error {
	if username == "" {
		return nil
	}
	account, err := osuser.Lookup(username)
	if err != nil {
		return err
	}
	named := cmd.Env
	if err := osuser.Prepare(cmd, account); err != nil {
		return err
	}
	for _, pair := range named {
		if name, value, _ := strings.Cut(pair, "="); name != "" && os.Getenv(name) != value {
			cmd.Env = append(cmd.Env, pair)
		}
	}
	return nil
}

func ScopedProcessGroupsSupported() bool { return false }

func prepareStdioProcess(cmd *exec.Cmd, grouped bool) error {
	if grouped {
		return errors.New("scoped stdio process-tree cleanup is unsupported on Windows")
	}
	return nil
}

func terminateStdioProcess(cmd *exec.Cmd, grouped bool) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

func confirmStdioProcessDisposition(cmd *exec.Cmd, grouped bool) error {
	if grouped {
		return errors.New("scoped stdio process-tree disposition unsupported on Windows")
	}
	return nil
}
