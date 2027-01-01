package rootservice

import "fmt"

const (
	programPath = "/Library/PrivilegedHelperTools/bezhands-root"
	label       = "com.bezhands.root"
	unitPath    = "/Library/LaunchDaemons/" + label + ".plist"
)

// launchd accepts each connection and starts one program for it.
func units(uid int) map[string]string {
	return map[string]string{unitPath: fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>%s</string>
<key>ProgramArguments</key><array><string>%s</string><string>root-service</string></array>
<key>inetdCompatibility</key><dict><key>Wait</key><false/></dict>
<key>Sockets</key><dict><key>Listeners</key><dict>
<key>SockPathName</key><string>%s</string>
<key>SockPathOwner</key><integer>%d</integer>
<key>SockPathMode</key><integer>%d</integer>
</dict></dict>
<key>AbandonProcessGroup</key><true/>
</dict></plist>
`, label, programPath, socketPath, uid, 0o600)}
}

func startUnits() error { return run("launchctl", "bootstrap", "system", unitPath) }

func stopUnits() { _ = run("launchctl", "bootout", "system/"+label) }
