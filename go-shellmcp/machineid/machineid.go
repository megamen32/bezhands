// Package machineid tells two programs that they run on one computer, so that
// the panel can show that computer once.
package machineid

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

// FileVariable names another file with the machine ID. A client in a container
// has none of its own, or the one of its image: point it at the file of the host.
const FileVariable = "GPTADMIN_MACHINE_ID_FILE"

// NetworkHeader carries the public control source on executor responses.
const NetworkHeader = "X-BezHands-Control-Source"

// ID is presentation-only. Never use it to authenticate a registration,
// route a command, or change the machine pin recorded on a task or workspace.
func ID(network string) string {
	if strings.TrimSpace(network) == "" {
		return ""
	}
	return scopedID(network, observation())
}

var observation = sync.OnceValue(func() string {
	if runtime.GOOS == "linux" {
		for _, path := range []string{os.Getenv(FileVariable), "/etc/machine-id", "/var/lib/dbus/machine-id"} {
			if path == "" {
				continue
			}
			raw, err := os.ReadFile(path)
			if err == nil {
				if id := fromObservation(runtime.GOOS, string(raw)); id != "" {
					return id
				}
			}
		}
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var command *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		command = exec.CommandContext(ctx, "/usr/sbin/ioreg", "-rd1", "-c", "IOPlatformExpertDevice")
	case "windows":
		root := os.Getenv("SystemRoot")
		if !filepath.IsAbs(root) {
			return ""
		}
		command = exec.CommandContext(ctx, filepath.Join(root, "System32", "reg.exe"), "query", `HKLM\SOFTWARE\Microsoft\Cryptography`, "/v", "MachineGuid", "/reg:64")
	default:
		return ""
	}
	raw, err := command.Output()
	if err != nil {
		return ""
	}
	return fromObservation(runtime.GOOS, string(raw))
})

var (
	platformUUID       = regexp.MustCompile(`(?m)^\s*"IOPlatformUUID"\s*=\s*"([[:xdigit:]-]+)"\s*$`)
	windowsMachineGUID = regexp.MustCompile(`(?im)^\s*MachineGuid[ \t]+REG_SZ[ \t]+([[:xdigit:]-]+)[ \t\r]*$`)
)

func fromObservation(platform, value string) string {
	switch platform {
	case "linux":
		value = strings.TrimSpace(value)
	case "darwin":
		match := platformUUID.FindStringSubmatch(value)
		if match == nil {
			return ""
		}
		value = match[1]
	case "windows":
		match := windowsMachineGUID.FindStringSubmatch(value)
		if match == nil {
			return ""
		}
		value = match[1]
	default:
		return ""
	}
	value = strings.ToLower(strings.ReplaceAll(value, "-", ""))
	if len(value) != 32 || value == strings.Repeat("0", 32) {
		return ""
	}
	if _, err := hex.DecodeString(value); err != nil {
		return ""
	}
	return platform + "\x00" + value
}

func scopedID(network, observed string) string {
	network = strings.TrimSpace(network)
	if network == "" || observed == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("gptadmin-ui-physical-machine-v2\x00" + network + "\x00" + observed))
	return "p" + hex.EncodeToString(sum[:])
}

var shape = regexp.MustCompile(`^p[0-9a-f]{64}$`)

// Valid tells whether a program sent an ID that this package makes.
func Valid(id string) bool { return shape.MatchString(id) }
