//go:build !linux

package nodebudget

import "os/exec"

// Warning reports no startup warning on platforms without Linux cgroups.
func Warning() string { return "" }

func Enable() error                   { return nil }
func Prepare(cmd *exec.Cmd) *exec.Cmd { return cmd }
func Start(cmd *exec.Cmd) error       { return cmd.Start() }
