package mcpclient

import (
	"errors"
	"os"
	"os/exec"
	"testing"
)

func TestClassifyStdioLaunchError(t *testing.T) {
	for _, tc := range []struct {
		name             string
		launchErr, probe error
		missing          bool
	}{
		{"missing from PATH", &exec.Error{Name: "fixture", Err: exec.ErrNotFound}, nil, true},
		{"missing explicit file", os.ErrNotExist, os.ErrNotExist, true},
		{"present file with missing interpreter or working directory", os.ErrNotExist, nil, false},
		{"permission denied", os.ErrPermission, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyStdioLaunchError("fixture", tc.launchErr, tc.probe)
			if errors.Is(got, ErrStdioExecutableNotFound) != tc.missing || (!tc.missing && !errors.Is(got, tc.launchErr)) {
				t.Fatalf("misclassified launch error: %v", got)
			}
			if tc.missing && protectedStdioError(got, true) != ErrStdioExecutableNotFound {
				t.Fatal("protected environment lost the safe cause")
			}
		})
	}
}
