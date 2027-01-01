package rootservice

import (
	"net"

	"golang.org/x/sys/unix"
)

const settingsDir = "/etc/bezhands-root"

func peer(conn *net.UnixConn) (uid int, err error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return -1, err
	}
	var cred *unix.Ucred
	if failed := raw.Control(func(fd uintptr) { cred, err = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) }); failed != nil {
		return -1, failed
	}
	if err != nil {
		return -1, err
	}
	return int(cred.Uid), nil
}
