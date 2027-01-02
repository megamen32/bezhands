//go:build !linux

package nodebudget_test

import (
	"testing"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/nodebudget"
)

func TestOptionalBudgetIsNoOpOnNonLinux(t *testing.T) {
	if err := nodebudget.Enable(); err != nil {
		t.Fatalf("optional Linux resource budget: %v", err)
	}
	if got := nodebudget.Warning(); got != "" {
		t.Fatalf("unsupported platform warning = %q, want empty", got)
	}
}
