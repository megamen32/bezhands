//go:build !windows

package server

// The packages for these systems keep keys in folders of root already.
func closeInstallFolder() error    { return nil }
func canCloseInstallFolder() error { return nil }
