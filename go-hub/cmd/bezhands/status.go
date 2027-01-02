package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

type statusReport struct {
	Role        string `json:"role"`
	Scope       string `json:"scope"`
	State       string `json:"state"`
	Version     int    `json:"version"`
	Server      string `json:"server"`
	Health      string `json:"health,omitempty"`
	Device      string `json:"device,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Unit        string `json:"unit"`
	Program     string `json:"program"`
	Config      string `json:"config"`
}

type deviceIdentity struct {
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint"`
}

func (l layout) identityFile(env map[string]string) string {
	return filepath.Join(firstNonEmpty(env["SHELL_IDENTITY_DIR"], env["SHELLMCP_IDENTITY_DIR"], l.configDir), "shellmcp_identity.json")
}

func readIdentity(path string) deviceIdentity {
	var identity deviceIdentity
	if data, err := os.ReadFile(path); err == nil {
		json.Unmarshal(data, &identity)
	}
	return identity
}

// probeHealth asks the local Server once; it never waits.
func probeHealth(port string) string {
	client := &http.Client{Timeout: 3 * time.Second}
	response, err := client.Get("http://127.0.0.1:" + port + "/version")
	if err != nil {
		return "недоступен"
	}
	defer response.Body.Close()
	var payload struct {
		OK bool `json:"ok"`
	}
	json.NewDecoder(response.Body).Decode(&payload)
	if !payload.OK {
		return fmt.Sprintf("отвечает ошибкой (HTTP %d)", response.StatusCode)
	}
	return "ok"
}

// cmdStatus is the benign check: role, service state, Server address and the
// device the owner approves. Exit 1 when the service is not running.
func cmdStatus(l layout, args []string, stdout, stderr io.Writer) int {
	jsonOut := false
	flags := flag.NewFlagSet("status", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.BoolVar(&jsonOut, "json", false, "machine-readable status")
	if err := flags.Parse(args); err != nil || flags.NArg() > 0 {
		return usageError(stderr, errors.New("usage: bezhands status [--json]"))
	}
	env := readEnv(l.envFile())
	role := savedRole(env)
	if role == "" {
		return failure(stderr, errNotInstalled)
	}
	unit := l.installedRoleUnit(role)
	report := statusReport{
		Role: roleName(role), Scope: l.scope, Unit: unit, Program: l.home, Config: l.configDir,
		State:   l.unitActive(unit),
		Version: readBuildMarker(l.buildMarker()).BuildVersion,
		Server:  firstNonEmpty(env["HUB_PUBLIC_URL"], env["HUB_URL"]),
	}
	if role == "node" {
		report.Health = probeHealth(env["HUB_PORT"])
	}
	if identity := readIdentity(l.identityFile(env)); identity.Fingerprint != "" {
		report.Device, report.Fingerprint = identity.Name, identity.Fingerprint
	}
	if jsonOut {
		data, _ := json.MarshalIndent(report, "", "  ")
		fmt.Fprintln(stdout, string(data))
	} else {
		fmt.Fprintf(stdout, "BezHands %s: %s (v%d)\n  служба: %s   программа: %s   настройки: %s\n  Server: %s\n",
			report.Role, report.State, report.Version, report.Unit, report.Program, report.Config, report.Server)
		if role == "node" {
			fmt.Fprintf(stdout, "  здоровье: %s\n", report.Health)
		}
		if report.Device != "" {
			fmt.Fprintf(stdout, "  это устройство: %s  отпечаток %s\n", report.Device, report.Fingerprint)
		}
		if report.State != "active" {
			fmt.Fprintf(stdout, "  служба не работает: journalctl -u %s\n", report.Unit)
		}
	}
	if report.State != "active" {
		return 1
	}
	return 0
}
