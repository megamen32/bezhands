// Package workerstorage describes the detached worker journal's on-disk entries.
package workerstorage

import "strings"

// IsOperationEntry reports whether a directory entry counts as worker activity.
// Dot-prefixed entries are bookkeeping (for example, the capacity lock).
func IsOperationEntry(name string) bool {
	return !strings.HasPrefix(name, ".")
}
