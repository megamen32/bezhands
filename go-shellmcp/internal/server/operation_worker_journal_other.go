//go:build !linux && !darwin && !windows

package server

import (
	"context"
	"errors"
	"github.com/megamen32/gptadmin/go-shellmcp/internal/hub"
	"github.com/megamen32/gptadmin/go-shellmcp/internal/shell"
	"io/fs"
	"time"
)

func (s *Server) reconcileDetachedOperation(operationRecord, time.Time) (workerTerminalPayload, workerRecovery, error) {
	return workerTerminalPayload{}, workerOutcomeUnknown, errors.New("detached worker reconciliation unavailable on this platform")
}

func (s *Server) SetDetachedWorkerExecutable(string)            {}
func DetachedWorkerCLI(context.Context, []string) (bool, error) { return false, nil }
func (s *Server) runDetachedShellCallback(context.Context, string, string, shell.Request, ...map[string]any) (hub.TaskResult, bool) {
	return hub.TaskResult{}, false
}
func (s *Server) cancelDetachedWorkerByJob(string) {}
func (s *Server) releaseDetachedOperation(string)  {}
func (s *Server) sweepWorkerStorage(time.Time)     {}

func privateWorkerMode(info fs.FileInfo, perm fs.FileMode) bool { return info.Mode().Perm() == perm }
