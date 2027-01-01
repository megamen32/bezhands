package rootservice

import (
	"net"

	"golang.org/x/sys/unix"
)

const settingsDir = "/private/etc/bezhands-root"

func peer(conn *net.UnixConn) (uid int, err error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return -1, err
	}
	var cred *unix.Xucred
	if failed := raw.Control(func(fd uintptr) { cred, err = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED) }); failed != nil {
		return -1, failed
	}
	if err != nil {
		return -1, err
	}
	return int(cred.Uid), nil
}
