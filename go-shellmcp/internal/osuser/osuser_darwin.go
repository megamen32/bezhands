//go:build darwin

package osuser

import (
	"errors"
	"syscall"
)

const Supported = true

// processRights tells settid to drop the user of the thread again. It is
// KAUTH_UID_NONE and KAUTH_GID_NONE of the system.
const processRights = ^uint32(0) - 99

// become uses the call behind pthread_setugid_np: files are opened with the
// user of the thread, signals and new processes keep that of the process. The
// system looks the groups of the account up by itself.
func become(account Account) (restore func() error, err error) {
	if account.UID == 0 {
		return nil, errNotOrdinary
	}
	undo := func() error { return settid(processRights, processRights) }
	if err := settid(account.UID, account.GID); err != nil {
		return nil, err
	}
	if uint32(syscall.Geteuid()) != account.UID {
		return nil, errors.Join(ErrUnsupported, undo())
	}
	return undo, nil
}

func settid(uid, gid uint32) error {
	if _, _, code := syscall.RawSyscall(syscall.SYS_SETTID, uintptr(uid), uintptr(gid), 0); code != 0 {
		return code
	}
	return nil
}
