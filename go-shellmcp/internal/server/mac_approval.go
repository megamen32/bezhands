package server

import (
	"context"
	"errors"
	"github.com/megamen32/gptadmin/go-shellmcp/internal/shell"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

type macOwnerKey struct{}

const approvalHelper = "/Library/PrivilegedHelperTools/com.bezrabotnyi.gptadmin-approval.app/Contents/MacOS/gptadmin-approve"

func approvalArgs(a map[string]any, owner bool) ([]string, error) {
	if a["action"] == "status" && len(a) == 1 {
		return []string{"--mode"}, nil
	}
	if !owner {
		return nil, errors.New("authenticated owner queue required")
	}
	if a["action"] == "set_mode" && len(a) == 2 && (a["mode"] == "manual" || a["mode"] == "automatic") {
		return []string{"--set-mode", a["mode"].(string)}, nil
	}
	reason, _ := a["reason"].(string)
	argv, _ := a["argv"].([]any)
	if a["action"] != "run" || len(a) != 3 || strings.TrimSpace(reason) == "" || len(reason) > 1024 || len(argv) == 0 || len(argv) > 256 {
		return nil, errors.New("expected status, set_mode with mode, or run with reason and argv")
	}
	args := []string{"--owner-request", "--reason", reason, "--"}
	for i, v := range argv {
		arg, ok := v.(string)
		if !ok || i == 0 && !filepath.IsAbs(arg) {
			return nil, errors.New("expected absolute program and string arguments")
		}
		args = append(args, arg)
	}
	return args, nil
}

func (s *Server) macApproval(ctx context.Context, a map[string]any) (map[string]any, error) {
	args, err := approvalArgs(a, ctx.Value(macOwnerKey{}) == true)
	if err != nil {
		return nil, err
	}
	installed := runtime.GOOS == "darwin" && protectedMacHelper()
	if !installed || os.Geteuid() != 0 || s.usesSSH() {
		if args[0] != "--mode" {
			return nil, errors.New("system Client and protected GPTAdmin Approval required")
		}
		return mcpText("System approval unavailable", map[string]any{"installed": installed, "available": false}), nil
	}
	req := shell.Request{Argv: append([]string{approvalHelper}, args...), RunAsUser: "root", Cwd: "/", Timeout: s.cfg.ExecTimeout, SpillDir: s.cfg.SpillDir, InheritedEnvironment: []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin"}}
	ctx = context.WithValue(ctx, approvalInvocation{}, true)
	result := s.runShell(ctx, req)
	if result.Error != "" {
		return nil, errors.New(result.Error)
	}
	if args[0] == "--owner-request" {
		return mcpText("Approval request finished; check returncode", result), nil
	}
	mode := strings.TrimSpace(result.Stdout)
	if result.ReturnCode != 0 || (mode != "manual" && mode != "automatic") {
		return nil, errors.New("mode unavailable or local confirmation declined")
	}
	return mcpText(mode, map[string]any{"installed": true, "available": true, "mode": mode}), nil
}
