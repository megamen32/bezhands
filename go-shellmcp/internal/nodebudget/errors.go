package nodebudget

import "errors"

// ErrMissingController means an observed cgroup v2 hierarchy cannot enforce
// the mandatory resource budget. Retrying startup cannot enable a controller.
var ErrMissingController = errors.New("Node budget unavailable")
