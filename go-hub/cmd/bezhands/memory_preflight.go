package main

import (
	"fmt"
	"os"
	"runtime"
	"strings"
)

// memoryControllerProblem decides from observed controller data without I/O.
func memoryControllerProblem(controllers string, readErr error) error {
	const message = "cgroup v2 memory controller is unavailable; Full requires kernel memory limits. See docs/GPTADMIN_RUNTIME_BUDGET.md; no boot changes were made"
	if readErr != nil {
		return fmt.Errorf("%s: %w", message, readErr)
	}
	for _, name := range strings.Fields(controllers) {
		if name == "memory" {
			return nil
		}
	}
	return fmt.Errorf("%s", message)
}

func requireNodeMemoryController() error {
	if runtime.GOOS != "linux" {
		return nil
	}
	raw, err := os.ReadFile("/sys/fs/cgroup/cgroup.controllers")
	return memoryControllerProblem(string(raw), err)
}
