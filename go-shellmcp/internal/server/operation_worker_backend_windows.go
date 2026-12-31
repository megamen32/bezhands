//go:build windows

package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/shell"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// A Windows worker is a process of its own: outside the executor's console,
// process group and, where the job allows it, its job object. A scheduled task
// or service that stops the executor ends that job.
func detachedWorkerBackend() string { return "process" }

// currentWorkerBoot names this boot of Windows. The kernel counts boots in the
// prefetch parameters since Windows 8; without the counter no worker starts.
func currentWorkerBoot() (string, error) {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Memory Management\PrefetchParameters`, registry.QUERY_VALUE)
	if err != nil {
		return "", errors.New("worker boot identity unavailable")
	}
	defer key.Close()
	boot, _, err := key.GetIntegerValue("BootId")
	if err != nil || boot == 0 {
		return "", errors.New("worker boot identity unavailable")
	}
	return fmt.Sprintf("windows-boot-%d", boot), nil
}

func detachedWorkerInvocation(context.Context, string) (string, error) {
	return workerRandomInvocation()
}

const (
	workerCreateFlags = windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW
	workerBreakaway   = windows.CREATE_BREAKAWAY_FROM_JOB
)

// launchDetachedWorker leaves the executor's job when that job permits it. A
// job that forbids it keeps the worker, which then survives an update by the
// executor's own exit but not a stop of the whole job; recovery then answers
// task_outcome_unknown and never starts the command again.
func (s *Server) launchDetachedWorker(_ context.Context, _ workerRunIdentity, _ shell.Request, args []string) error {
	err := startWorkerProcess(s.detachedWorkerExecutable, args, workerCreateFlags|workerBreakaway)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		err = startWorkerProcess(s.detachedWorkerExecutable, args, workerCreateFlags)
	}
	return err
}

func startWorkerProcess(executable string, args []string, flags uint32) error {
	cmd := exec.Command(executable, args...)
	cmd.Env = os.Environ()
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags, HideWindow: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	// Release the handle while this executor lives; the worker goes on alone.
	go func() { _ = cmd.Wait() }()
	return nil
}

// A worker inherits the token, environment and limits of the executor.
func workerConfinement() map[string]string { return nil }
func currentUmask() (int, bool)            { return 0, false }
func applyUmask(int)                       {}

func commandResourceLimits() map[string][2]uint64           { return nil }
func applyResourceLimits(wanted map[string][2]uint64) error { return nil }
