//go:build linux && (amd64 || arm64)

package osuser

import (
	"errors"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

const Supported = true

const unchanged = ^uintptr(0)

// become changes only the calling thread: the raw system calls, unlike
// syscall.Setuid, are not repeated on the others. The real and the saved user
// stay root, so the account can neither signal nor trace this process. The
// effective user decides about files, and with it go all capabilities.
func become(account Account) (restore func() error, err error) {
	if account.UID == 0 {
		return nil, errNotOrdinary
	}
	before, err := unix.Getgroups()
	if err != nil {
		return nil, err
	}
	groups := make([]uint32, len(before))
	for i, id := range before {
		groups[i] = uint32(id)
	}
	uid, gid := unix.Geteuid(), unix.Getegid()
	undo := func() error {
		return errors.Join(setUser(uint32(uid)), setGroup(uint32(gid)), setGroups(groups))
	}
	for _, change := range []func() error{
		func() error { return setGroups(account.Groups) },
		func() error { return setGroup(account.GID) },
		func() error { return setUser(account.UID) },
		// The kernel opens /proc/<pid> to the new user unless this is off.
		func() error { return unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0) },
	} {
		if err := change(); err != nil {
			return nil, errors.Join(err, undo())
		}
	}
	return undo, nil
}

func setUser(id uint32) error {
	return raw(unix.SYS_SETRESUID, unchanged, uintptr(id), unchanged)
}

func setGroup(id uint32) error {
	return raw(unix.SYS_SETRESGID, unchanged, uintptr(id), unchanged)
}

func setGroups(ids []uint32) error {
	if len(ids) == 0 {
		return raw(unix.SYS_SETGROUPS, 0, 0, 0)
	}
	return raw(unix.SYS_SETGROUPS, uintptr(len(ids)), uintptr(unsafe.Pointer(&ids[0])), 0)
}

func raw(call, a, b, c uintptr) error {
	if _, _, code := syscall.RawSyscall(call, a, b, c); code != 0 {
		return code
	}
	return nil
}
