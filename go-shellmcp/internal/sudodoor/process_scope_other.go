//go:build !linux

package sudodoor

import "os/exec"

func inCommandScope(command *exec.Cmd) *exec.Cmd { return command }
func scopeUnit(*exec.Cmd) string                 { return "" }
func OrphanedCommandScopes() ([]string, error)   { return nil, nil }
