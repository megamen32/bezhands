package runtime

import (
	"errors"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/nodebudget"
)

// NodeBudgetExitCode uses EX_CONFIG for a missing controller so the generated
// service can stop retrying until the operator changes the host configuration.
func NodeBudgetExitCode(err error) int {
	if errors.Is(err, nodebudget.ErrMissingController) {
		return 78
	}
	return 1
}

// EnableNodeBudget runs only in the unified Node, before starting its executor.
func EnableNodeBudget() error { return nodebudget.Enable() }
