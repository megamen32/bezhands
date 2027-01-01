package sudodoor

import "golang.org/x/sys/unix"

// Dup makes to another name of from.
func Dup(from, to int) error { return unix.Dup3(from, to, 0) }
