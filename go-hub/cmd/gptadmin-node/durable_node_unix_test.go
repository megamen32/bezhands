//go:build linux || darwin

package main

import (
	"syscall"
)

const executableSuffix = ""

type nodeGroup struct{}

func baseNodeEnv() []string { return nil }

// launch starts the node as the leader of its own process group.
func (n *restartableNode) launch() {
	n.cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := n.cmd.Start(); err != nil {
		n.t.Fatal(err)
	}
}

// stop signals the whole process group, as a service manager or a crash does.
func (n *restartableNode) stop(signal syscall.Signal) {
	if n.cmd != nil {
		_ = syscall.Kill(-n.cmd.Process.Pid, signal)
		_ = n.cmd.Wait()
		n.cmd = nil
	}
}

func (n *restartableNode) shutdown() { n.stop(syscall.SIGTERM) }
