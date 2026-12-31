//go:build linux || darwin

package server

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// lockWorkerFile takes the exclusive kernel lease that the kernel drops with
// the process. Without wait a held lease returns errWorkerLockBusy.
func lockWorkerFile(f *os.File, wait bool) error {
	how := syscall.LOCK_EX
	if !wait {
		how |= syscall.LOCK_NB
	}
	err := syscall.Flock(int(f.Fd()), how)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return errWorkerLockBusy
	}
	return err
}

// privateWorkerMode: the worker storage is readable by its owner only.
func privateWorkerMode(info fs.FileInfo, perm fs.FileMode) bool {
	return info.Mode().Perm() == perm
}
