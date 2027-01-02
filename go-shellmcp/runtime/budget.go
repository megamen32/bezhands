package runtime

import "github.com/megamen32/gptadmin/go-shellmcp/internal/nodebudget"

// EnableNodeBudget runs only in the unified Node, before starting its executor.
func EnableNodeBudget() error { return nodebudget.Enable() }

// NodeBudgetWarning reports why the optional cgroup budget was not enabled.
func NodeBudgetWarning() string { return nodebudget.Warning() }
