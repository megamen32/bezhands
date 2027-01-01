package nodebudget

import "errors"

// ErrMemoryController identifies a host on which the required hard limit
// cannot be enforced. Other budget failures retain their original errors.
var ErrMemoryController = errors.New("cgroup v2 memory controller is unavailable; see docs/GPTADMIN_RUNTIME_BUDGET.md")
