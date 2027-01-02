package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	fullUnit         = "bezhands-full.service"
	clientUnit       = "bezhands-client.service"
	updateUnit       = "bezhands-update.service"
	timerUnit        = "bezhands-update.timer"
	scheduled        = "bezhands-scheduled-update.service"
	legacyFullUnit   = "gptadmin-hub.service"
	legacyClientUnit = "shellmcp.service"
	legacyUpdateUnit = "gptadmin-auto-update.service"
	legacyTimerUnit  = "gptadmin-auto-update.timer"
	legacyScheduled  = "gptadmin-scheduled-update.service"
)

// Deprecated source-level aliases keep older helper code compiling while the
// installed public names are BezHands Full/Client.
const (
	hubUnit      = fullUnit
	shellmcpUnit = clientUnit
)

var legacyUnitAliases = map[string]string{
	legacyFullUnit: fullUnit, legacyClientUnit: clientUnit,
	legacyUpdateUnit: updateUnit, legacyTimerUnit: timerUnit,
	legacyScheduled: scheduled,
}

// roleUnit is the service that runs the installed role.
func roleUnit(role string) string {
	if role == "executor" {
		return clientUnit
	}
	return fullUnit
}

func legacyRoleUnit(role string) string {
	if role == "executor" {
		return legacyClientUnit
	}
	return legacyFullUnit
}

func (l layout) hubUnitText() string {
	return fmt.Sprintf("\n[Unit]\nDescription=BezHands Full\nAfter=network-online.target\nWants=network-online.target\n\n[Service]\n"+
		"Delegate=cpu memory\nEnvironment=GPTADMIN_NODE_BUDGET=1\nType=simple\nEnvironmentFile=%s\nExecStart=%s\nRestart=always\nRestartSec=3\n\n"+
		"[Install]\nWantedBy=%s\n", l.envFile(), filepath.Join(l.binDir(), "gptadmin-node"), l.wantedBy())
}

func (l layout) shellmcpUnitText() string {
	return fmt.Sprintf("\n[Unit]\nDescription=BezHands Client\nAfter=network-online.target\nWants=network-online.target\n\n[Service]\n"+
		"Type=simple\nEnvironmentFile=%s\nExecStart=%s\nRestart=always\nRestartSec=3\n\n[Install]\nWantedBy=%s\n",
		l.envFile(), filepath.Join(l.binDir(), "shellmcp"), l.wantedBy())
}

func (l layout) updateUnitText(trigger string) string {
	return fmt.Sprintf("[Unit]\nDescription=BezHands automatic update runner\nAfter=network-online.target\nWants=network-online.target\n\n"+
		"[Service]\nType=oneshot\nEnvironmentFile=%s\nExecStart=%s --%s update --auto --trigger %s\n", l.envFile(), l.cliPath, l.scope, trigger)
}

func (l layout) timerText(intervalSec int) string {
	return fmt.Sprintf("[Unit]\nDescription=Run BezHands automatic update periodically\n\n[Timer]\nOnBootSec=5min\nOnUnitActiveSec=%ds\n"+
		"RandomizedDelaySec=1800s\nPersistent=true\nUnit=%s\n\n[Install]\nWantedBy=timers.target\n", intervalSec, scheduled)
}

// writeUnits installs the units of a role. The update timer follows the
// GPTADMIN_AUTO_UPDATE switch in env.
func (l layout) writeUnits(role string, env map[string]string) error {
	dir := l.unitDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	units := map[string]string{
		updateUnit:     l.updateUnitText("server"),
		scheduled:      l.updateUnitText("timer"),
		roleUnit(role): l.unitText(role),
	}
	if autoUpdateEnabled(env) {
		units[timerUnit] = l.timerText(autoUpdateInterval(env))
	} else if err := os.Remove(filepath.Join(dir, timerUnit)); err != nil && !os.IsNotExist(err) {
		return err
	}
	for name, text := range units {
		if err := writeFileAtomic(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			return err
		}
	}
	// Keep old unit paths as compatibility aliases, never as second services.
	// Remove after 1.2.8.1 once rollback references no longer need them.
	for legacy, current := range legacyUnitAliases {
		path := filepath.Join(dir, legacy)
		if info, err := os.Lstat(path); err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				if target, _ := os.Readlink(path); target == current {
					continue
				}
			}
			if err := os.Remove(path); err != nil {
				return err
			}
		}
		if err := os.Symlink(current, path); err != nil && !os.IsExist(err) {
			return err
		}
	}
	return nil
}

func (l layout) unitText(role string) string {
	if role == "executor" {
		return l.shellmcpUnitText()
	}
	return l.hubUnitText()
}

func autoUpdateEnabled(env map[string]string) bool {
	switch strings.ToLower(firstNonEmpty(os.Getenv("GPTADMIN_AUTO_UPDATE"), env["GPTADMIN_AUTO_UPDATE"])) {
	case "false", "0", "no", "off":
		return false
	}
	return true
}

func autoUpdateInterval(env map[string]string) int {
	if interval := atoi(env["GPTADMIN_AUTO_UPDATE_INTERVAL_SEC"]); interval > 0 {
		return interval
	}
	return 21600
}

func (l layout) systemctlRun(args ...string) error {
	out, err := l.systemctl(args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl %s failed: %s", strings.Join(args, " "), strings.TrimSpace(string(out)))
	}
	return nil
}

func (l layout) unitActive(name string) string {
	out, err := l.systemctl("is-active", name).Output()
	if err != nil && strings.TrimSpace(string(out)) == "" {
		return "unknown"
	}
	return strings.TrimSpace(string(out))
}

// enableStart enables a unit and (re)starts it.
func (l layout) enableStart(name string) error {
	if err := l.systemctlRun("enable", name); err != nil {
		return err
	}
	return l.systemctlRun("restart", name)
}

// healthTimeout bounds the wait for the local hub; GPTADMIN_HEALTH_TIMEOUT_S
// lets a slow device ask for longer.
func healthTimeout() time.Duration {
	if seconds := atoi(os.Getenv("GPTADMIN_HEALTH_TIMEOUT_S")); seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	return 90 * time.Second
}

// waitHubHealth polls the local hub until /version answers ok.
func waitHubHealth(port string, timeout time.Duration) error {
	url := fmt.Sprintf("http://127.0.0.1:%s/version", port)
	client := &http.Client{Timeout: 5 * time.Second}
	deadline := time.Now().Add(timeout)
	last := ""
	for {
		var payload struct {
			OK   bool   `json:"ok"`
			Name string `json:"name"`
		}
		if response, err := client.Get(url); err == nil {
			json.NewDecoder(response.Body).Decode(&payload)
			response.Body.Close()
			if payload.OK && (payload.Name == "gptadmin_hub" || payload.Name == "gptadmin-go-hub") {
				return nil
			}
			last = fmt.Sprintf("HTTP %d from %s", response.StatusCode, url)
		} else {
			last = "no answer from " + url
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("local Server health check failed (%s)", last)
		}
		time.Sleep(2 * time.Second)
	}
}

// ensureLinger keeps user units alive without an open session; it reports,
// never fails, the installation.
func (l layout) ensureLinger(stdout io.Writer) {
	user := l.lingerUser()
	if user == "" {
		return
	}
	read := func() string {
		out, _ := exec.Command("loginctl", "show-user", user, "--property=Linger", "--value").Output()
		return strings.TrimSpace(string(out))
	}
	if read() != "yes" {
		exec.Command("loginctl", "enable-linger", user).Run()
		if read() != "yes" {
			exec.Command("sudo", "-n", "loginctl", "enable-linger", user).Run()
		}
	}
	if read() == "yes" {
		fmt.Fprintf(stdout, "Службы BezHands работают и без открытой сессии (linger включён для %s).\n", user)
		return
	}
	fmt.Fprintf(stdout, "Без открытой сессии (ssh, терминал) службы пользователя останавливаются. Чтобы работали всегда: sudo loginctl enable-linger %s\n", user)
}

func (l layout) lingerUser() string {
	if os.Geteuid() == 0 && envOr("SUDO_USER", "") != "" && os.Getenv("SUDO_USER") != "root" {
		return os.Getenv("SUDO_USER")
	}
	if current, err := exec.Command("id", "-un").Output(); err == nil {
		return strings.TrimSpace(string(current))
	}
	return ""
}

var errNotInstalled = errors.New("BezHands installation was not found. Run: bezhands setup")
