//go:build !darwin

package server

func protectedMacHelper() bool { return false }
