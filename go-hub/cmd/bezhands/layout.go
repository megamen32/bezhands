package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// layout is where one scope keeps the program, its configuration and units.
// It mirrors the Python installer so an existing installation updates in place.
type layout struct {
	scope     string // "system" or "user"
	userHome  string
	home      string // GPTADMIN_HOME: program files
	configDir string // gptadmin.env, identity and device tokens
	cliPath   string // the bezhands executable on PATH
	logDir    string
}

func newLayout(scope string) (layout, error) {
	if scope == "" {
		switch strings.ToLower(strings.TrimSpace(os.Getenv("GPTADMIN_INSTALL_MODE"))) {
		case "user", "userspace", "local", "nonroot":
			scope = "user"
		case "system", "root", "admin":
			scope = "system"
		default:
			scope = "system"
			if os.Geteuid() != 0 {
				scope = "user"
			}
		}
	}
	if scope != "user" && scope != "system" {
		return layout{}, errors.New("install mode must be --system or --user")
	}
	userHome, _ := os.UserHomeDir()
	userHome = invokingUserHome(userHome)
	home, configDir, cliPath, logDir := "/opt/gptadmin", "/etc/gptadmin", "/usr/local/bin/bezhands", "/var/log/gptadmin"
	if scope == "user" {
		home = filepath.Join(userHome, ".local", "share", "gptadmin")
		configDir = filepath.Join(userHome, ".config", "gptadmin")
		cliPath = filepath.Join(userHome, ".local", "bin", "bezhands")
		logDir = filepath.Join(userHome, ".local", "state", "gptadmin", "logs")
	}
	home = envOr("GPTADMIN_HOME", home)
	configDir = envOr("GPTADMIN_CONFIG_DIR", configDir)
	cliPath = envOr("GPTADMIN_CLI_PATH", cliPath)
	logDir = envOr("GPTADMIN_LOG_DIR", logDir)
	return layout{scope, userHome, home, configDir, cliPath, logDir}, nil
}

// missingDirs lists the directories MkdirAll(home) creates, outermost first,
// so a refused attempt can take them back. Nothing above the user's home is
// touched; os.Remove leaves a directory that received anything in the meantime.
func (l layout) missingDirs() []string {
	var missing []string
	for dir := l.home; ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(dir); err == nil {
			break
		}
		missing = append([]string{dir}, missing...)
		if dir == l.userHome || filepath.Dir(dir) == dir {
			break
		}
	}
	return missing
}

// invokingUserHome keeps `sudo ... --user` on the original user's files.
func invokingUserHome(fallback string) string {
	if value := os.Getenv("GPTADMIN_USER_HOME"); value != "" {
		return value
	}
	sudoUser := os.Getenv("SUDO_USER")
	if os.Geteuid() == 0 && sudoUser != "" && sudoUser != "root" {
		if out, err := exec.Command("getent", "passwd", sudoUser).Output(); err == nil {
			if fields := strings.Split(strings.TrimSpace(string(out)), ":"); len(fields) > 5 && fields[5] != "" {
				return fields[5]
			}
		}
		return filepath.Join("/home", sudoUser)
	}
	return fallback
}

func envOr(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func (l layout) binDir() string    { return filepath.Join(l.home, "bin") }
func (l layout) publicDir() string { return filepath.Join(l.home, "public") }
func (l layout) envFile() string   { return filepath.Join(l.configDir, "gptadmin.env") }
func (l layout) tokenFile() string { return filepath.Join(l.configDir, "mcp-relay.token") }
func (l layout) buildMarker() string {
	return filepath.Join(l.home, "gptadmin_installed_build.json")
}

func (l layout) unitDir() string {
	if l.scope == "user" {
		return filepath.Join(l.userHome, ".config", "systemd", "user")
	}
	return "/etc/systemd/system"
}

func (l layout) wantedBy() string {
	if l.scope == "user" {
		return "default.target"
	}
	return "multi-user.target"
}

func (l layout) systemctl(args ...string) *exec.Cmd {
	if l.scope == "user" {
		args = append([]string{"--user"}, args...)
	}
	return exec.Command("systemctl", args...)
}

// requireRoot guards the system scope like the Python installer.
func (l layout) requireRoot() error {
	if l.scope == "system" && os.Geteuid() != 0 {
		return errors.New("run as root (sudo), or use --user")
	}
	return nil
}

// readEnv parses KEY=value lines; comments and blanks are ignored.
func readEnv(path string) map[string]string {
	values := map[string]string{}
	data, err := os.ReadFile(path)
	if err != nil {
		return values
	}
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if key, value, ok := strings.Cut(line, "="); ok {
			values[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	return values
}

// writeEnv replaces the env file atomically; it holds secrets, so 0600.
func writeEnv(path string, values map[string]string) error {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var text strings.Builder
	for _, key := range keys {
		text.WriteString(key + "=" + values[key] + "\n")
	}
	return writeFileAtomic(path, []byte(text.String()), 0o600)
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// installedBuild is the recorded build of the installed program files.
type installedBuild struct {
	BuildVersion int    `json:"build_version"`
	GitCommit    string `json:"git_commit"`
	PackageURL   string `json:"package_url"`
}

func readBuildMarker(path string) installedBuild {
	var build installedBuild
	if data, err := os.ReadFile(path); err == nil {
		json.Unmarshal(data, &build)
	}
	return build
}

// roleOf maps user-facing role names to the stored install role.
func roleOf(value string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "full", "node":
		return "node", nil
	case "client", "executor":
		return "executor", nil
	}
	return "", fmt.Errorf("role must be full or client (got %q)", value)
}

func roleName(role string) string {
	if role == "executor" {
		return "Client"
	}
	return "Full"
}

func atoi(value string) int {
	number, _ := strconv.Atoi(strings.TrimSpace(value))
	return number
}

func isHex(value string, length int) bool {
	if len(value) != length {
		return false
	}
	for _, char := range value {
		if !(char >= '0' && char <= '9' || char >= 'a' && char <= 'f') {
			return false
		}
	}
	return true
}
