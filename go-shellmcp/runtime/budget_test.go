package runtime

import (
	"errors"
	"fmt"
	"testing"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/nodebudget"
)

func TestNodeBudgetExitCodeKeepsMissingControllerDistinct(t *testing.T) {
	if got := NodeBudgetExitCode(fmt.Errorf("configure: %w", nodebudget.ErrMissingController)); got != 78 {
		t.Fatalf("missing controller exit code = %d, want 78", got)
	}
	for _, err := range []error{
		errors.New("explicit budget is invalid"),
		fmt.Errorf("configure: %w", errors.New("memory.max absent")),
	} {
		if got := NodeBudgetExitCode(err); got != 1 {
			t.Fatalf("%v exit code = %d, want 1", err, got)
		}
	}
}
