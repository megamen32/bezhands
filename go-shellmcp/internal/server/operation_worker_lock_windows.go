//go:build windows

package server

import (
	"errors"
	"io/fs"
	"os"

	"golang.org/x/sys/windows"
)

// lockWorkerFile takes an exclusive lock on the first byte. Windows drops it
// when the handle closes or the process ends, as flock does.
func lockWorkerFile(f *os.File, wait bool) error {
	flags := uint32(windows.LOCKFILE_EXCLUSIVE_LOCK)
	if !wait {
		flags |= windows.LOCKFILE_FAIL_IMMEDIATELY
	}
	err := windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, new(windows.Overlapped))
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_IO_PENDING) {
		return errWorkerLockBusy
	}
	return err
}

// Windows has no permission bits: Go reports 0777 or 0666 for every entry. The
// storage inherits the access list of the identity directory, which already
// guards the executor's private key.
func privateWorkerMode(fs.FileInfo, fs.FileMode) bool { return true }
