package rootservice

import (
	"fmt"
)

const (
	programPath = "/usr/local/libexec/bezhands-root"
	unitFolder  = "/etc/systemd/system/"
	socketUnit  = "bezhands-root.socket"
)

func units(uid int) map[string]string {
	return map[string]string{
		unitFolder + socketUnit: fmt.Sprintf(`[Unit]
Description=BezHands: root for one permitted command

[Socket]
ListenStream=%s
SocketUser=%d
SocketMode=0600
Accept=yes

[Install]
WantedBy=sockets.target
`, socketPath, uid),
		unitFolder + "bezhands-root@.service": fmt.Sprintf(`[Unit]
Description=BezHands: root for one permitted command

[Service]
ExecStart=%s root-service
StandardInput=socket
StandardOutput=null
StandardError=journal
KillMode=process
`, programPath),
	}
}

func startUnits() error {
	if err := run("systemctl", "daemon-reload"); err != nil {
		return err
	}
	return run("systemctl", "enable", "--now", socketUnit)
}

func stopUnits() { _ = run("systemctl", "disable", "--now", socketUnit) }
