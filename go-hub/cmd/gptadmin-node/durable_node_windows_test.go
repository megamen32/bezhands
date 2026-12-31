//go:build windows

package main

import (
	"os"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const executableSuffix = ".exe"

// nodeGroup is the job object of one node start, as a scheduled task or a
// service keeps it: stopping the task ends every process of the job.
type nodeGroup struct{ job windows.Handle }

// Windows programs need the system variables, such as SystemRoot, to start.
func baseNodeEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); !strings.HasPrefix(strings.ToUpper(name), "GPTADMIN_") && !strings.EqualFold(name, "PATH") {
			env = append(env, kv)
		}
	}
	return env
}

func (n *restartableNode) launch() {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		n.t.Fatal(err)
	}
	// A scheduled task lets its processes leave the job; the worker of a
	// command does so to outlive the node.
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK | windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		windows.CloseHandle(job)
		n.t.Fatal(err)
	}
	// The node starts no command before it is online, long after it joins the job.
	n.cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
	if err := n.cmd.Start(); err != nil {
		windows.CloseHandle(job)
		n.t.Fatal(err)
	}
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(n.cmd.Process.Pid))
	if err == nil {
		err = windows.AssignProcessToJobObject(job, process)
		windows.CloseHandle(process)
	}
	if err != nil {
		_ = n.cmd.Process.Kill()
		windows.CloseHandle(job)
		n.t.Fatal(err)
	}
	n.group.job = job
}

// stop ends the whole job at once, as stopping the scheduled task does. Windows
// has no gentler signal for a process without a console window.
func (n *restartableNode) stop(syscall.Signal) {
	if n.cmd != nil {
		_ = windows.TerminateJobObject(n.group.job, 1)
		_ = n.cmd.Wait()
		windows.CloseHandle(n.group.job)
		n.cmd, n.group.job = nil, 0
	}
}

func (n *restartableNode) shutdown() { n.stop(syscall.SIGTERM) }
