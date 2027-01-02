package runtime

import "github.com/megamen32/gptadmin/go-shellmcp/internal/nodebudget"

// ErrMemoryController means the mandatory kernel memory limit is unavailable.
var ErrMemoryController = nodebudget.ErrMemoryController

// EnableNodeBudget runs only in the unified Node, before starting its executor.
func EnableNodeBudget() error { return nodebudget.Enable() }
