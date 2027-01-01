package nodebudget

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// Set once, before the Node starts any goroutines that can launch work.
var work *os.File

// Enable splits a delegated systemd unit into two leaves. A browser or build
// must not be charged to the Hub's hard limit. Both leaves stop with the unit.
func Enable() error {
	if os.Getenv("GPTADMIN_NODE_BUDGET") == "" && os.Getenv("INVOCATION_ID") == "" {
		return nil
	}
	raw, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return err
	}
	group, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "0::/")
	unit := filepath.Base(group)
	if os.Getenv("GPTADMIN_NODE_BUDGET") == "" && unit != "gptadmin-hub.service" && !strings.HasPrefix(unit, "gptadmin-node@") {
		return nil
	}
	if os.Getenv("GPTADMIN_NODE_BUDGET") != "1" {
		return fmt.Errorf("missing or invalid managed Node budget")
	}
	os.Unsetenv("GPTADMIN_NODE_BUDGET")
	if !ok || !filepath.IsLocal(group) || !strings.HasSuffix(group, ".service") || strings.Contains(group, "\n") {
		return fmt.Errorf("Node budget requires a delegated cgroup v2 service")
	}
	const root = "/sys/fs/cgroup"
	base := filepath.Join(root, group)
	for _, scope := range []struct{ path, remedy string }{
		{root, "enable the controller through the supported host boot configuration"},
		{base, "check systemd slice policy and Delegate=cpu memory"},
	} {
		path := filepath.Join(scope.path, "cgroup.controllers")
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if controller := missingBudgetController(string(raw)); controller != "" {
			return fmt.Errorf("%w: %s controller unavailable at %s; %s (see docs/GPTADMIN_RUNTIME_BUDGET.md)", ErrMissingController, controller, path, scope.remedy)
		}
	}
	var info syscall.Sysinfo_t
	if err := syscall.Sysinfo(&info); err != nil {
		return err
	}
	ram := int64(info.Totalram) * int64(info.Unit)
	// A quota on the service or its slice throttles both leaves together.
	for dir := base; dir != root; dir = filepath.Dir(dir) {
		if dir != base { // The service ceiling includes commands, not machine RAM.
			raw, err := os.ReadFile(filepath.Join(dir, "memory.max"))
			if err != nil {
				return err
			}
			if value := strings.TrimSpace(string(raw)); value != "max" {
				ceiling, err := strconv.ParseInt(value, 10, 64)
				if err != nil {
					return err
				}
				ram = min(ram, ceiling)
			}
		}
		quota, err := os.ReadFile(filepath.Join(dir, "cpu.max"))
		if err != nil {
			return err
		}
		if !strings.HasPrefix(string(quota), "max ") {
			return fmt.Errorf("shared CPU quota on %s; migrate the Node service before starting", dir)
		}
	}
	soft, hard := MemoryBudget(ram)
	if value := os.Getenv("GPTADMIN_HUB_MEMORY_MIB"); value != "" {
		mib, err := strconv.ParseInt(value, 10, 32)
		if err != nil || mib < 1 || mib > 1024 {
			return fmt.Errorf("GPTADMIN_HUB_MEMORY_MIB must be in 1..1024")
		}
		hard = mib << 20
		soft = min(soft, hard*5/8)
	}
	cores, err := leafCores(os.Getenv("GOMAXPROCS"), os.Getenv("GPTADMIN_NODE_WORK_CPUS"))
	if err != nil {
		return err
	}
	for _, leaf := range []string{"hub", "work"} {
		if err := os.Mkdir(filepath.Join(base, leaf), 0755); err != nil && !os.IsExist(err) {
			return err
		}
	}
	for _, step := range []struct{ file, value string }{
		{"hub/cgroup.procs", "0"}, {"cgroup.subtree_control", "+cpu +memory"},
		{"hub/cpu.max", cpuQuota(cores.hub)}, {"work/cpu.max", cpuQuota(cores.work)},
		{"hub/cpu.weight", "1000"},
		{"hub/memory.max", strconv.FormatInt(hard, 10)}, {"hub/memory.swap.max", "0"},
	} {
		if err := os.WriteFile(filepath.Join(base, step.file), []byte(step.value), 0); err != nil {
			return err
		}
	}
	// Older managed units export 640MiB even when the owner set nothing.
	if value := os.Getenv("GOMEMLIMIT"); value == "" || value == "640MiB" {
		debug.SetMemoryLimit(soft)
	}
	work, err = os.Open(filepath.Join(base, "work"))
	return err
}

func missingBudgetController(raw string) string {
	available := strings.Fields(raw)
	for _, required := range []string{"memory", "cpu"} {
		if !slices.Contains(available, required) {
			return required
		}
	}
	return ""
}

// MemoryBudget returns Go's target and the hub leaf ceiling in bytes.
func MemoryBudget(ram int64) (int64, int64) {
	return min(ram/64*5, 640<<20), min(ram/4, 1024<<20)
}

// CLONE_INTO_CGROUP places the child before its first instruction or allocation.
func Prepare(cmd *exec.Cmd) *exec.Cmd {
	if work != nil {
		if cmd.SysProcAttr == nil {
			cmd.SysProcAttr = &syscall.SysProcAttr{}
		}
		cmd.SysProcAttr.UseCgroupFD = true
		cmd.SysProcAttr.CgroupFD = int(work.Fd())
	}
	return cmd
}

func Start(cmd *exec.Cmd) error { return Prepare(cmd).Start() }
