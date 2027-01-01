package main

import (
	"errors"
	"strings"
	"testing"
)

func TestFullUnitDoesNotRestartOnMissingMemoryController(t *testing.T) {
	l := layout{}
	if !strings.Contains(l.hubUnitText(), "RestartPreventExitStatus=78\\n") {
		t.Fatal("Full unit must not restart on permanent memory-controller failure")
	}
	if strings.Contains(l.shellmcpUnitText(), "RestartPreventExitStatus=78") {
		t.Fatal("Full's budget failure must not change standalone Client restart policy")
	}
}

func TestMemoryControllerProblem(t *testing.T) {
	for _, tc := range []struct {
		name, controllers string
		readErr           error
		wantError         bool
	}{
		{"normal", "cpu memory io pids", nil, false},
		{"dietpi", "cpuset cpu io pids", nil, true},
		{"exact name", "cpu memoryless", nil, true},
		{"unreadable", "", errors.New("permission denied"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := memoryControllerProblem(tc.controllers, tc.readErr)
			if (err != nil) != tc.wantError {
				t.Fatalf("got %v, wantError=%v", err, tc.wantError)
			}
			if err != nil && !strings.Contains(err.Error(), "cgroup v2 memory controller") {
				t.Fatalf("missing actionable diagnostic: %v", err)
			}
			if tc.readErr != nil && !errors.Is(err, tc.readErr) {
				t.Fatalf("lost read error: %v", err)
			}
		})
	}
}
