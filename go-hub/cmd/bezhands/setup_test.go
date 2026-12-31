package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fixture is a throwaway user installation: a home, a config dir, a PATH
// with recording systemctl/loginctl stubs and a local release directory.
type fixture struct {
	t       *testing.T
	root    string
	home    string
	config  string
	cli     string
	logs    string
	logFile string
	repo    string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	f := &fixture{t: t, root: root, home: filepath.Join(root, "home"), repo: filepath.Join(root, "repo")}
	f.config = filepath.Join(f.home, ".config", "gptadmin")
	f.cli = filepath.Join(f.home, ".local", "bin", "bezhands")
	f.logs = filepath.Join(f.home, ".local", "state", "gptadmin", "logs")
	f.logFile = filepath.Join(root, "systemctl.log")
	stub := filepath.Join(root, "stub")
	os.MkdirAll(stub, 0o755)
	os.MkdirAll(f.repo, 0o755)
	f.executable(filepath.Join(stub, "systemctl"), `#!/bin/sh
echo "$*" >> "$SYSTEMCTL_LOG"
while [ "$1" = --user ]; do shift; done
state=${SYSTEMCTL_STATE:-active}
case "$1" in is-active) echo "$state"; [ "$state" = active ] ;; esac
`)
	f.executable(filepath.Join(stub, "loginctl"), "#!/bin/sh\necho \"loginctl $*\" >> \"$SYSTEMCTL_LOG\"\n[ \"$1\" != show-user ] || echo yes\n")
	t.Setenv("PATH", stub+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", f.home)
	t.Setenv("SYSTEMCTL_LOG", f.logFile)
	t.Setenv("GPTADMIN_HOME", f.home)
	t.Setenv("GPTADMIN_CONFIG_DIR", f.config)
	t.Setenv("GPTADMIN_CLI_PATH", f.cli)
	t.Setenv("GPTADMIN_LOG_DIR", f.logs)
	t.Setenv("GPTADMIN_USER_HOME", f.home)
	t.Setenv("GPTADMIN_INSTALL_MODE", "user")
	t.Setenv("GPTADMIN_HEALTH_TIMEOUT_S", "1")
	t.Setenv("GPTADMIN_INSTALL_ROLE", "")
	t.Setenv("GPTADMIN_RELEASES_URL", "")
	return f
}

func (f *fixture) executable(path, text string) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) bezhands(stdin string, args ...string) (int, string, string) {
	f.t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(args, strings.NewReader(stdin), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func (f *fixture) calls() string {
	data, _ := os.ReadFile(f.logFile)
	return string(data)
}

func (f *fixture) read(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		f.t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func (f *fixture) env() map[string]string { return readEnv(filepath.Join(f.config, "gptadmin.env")) }

func (f *fixture) expect(code int, out, errOut string, want int, texts ...string) {
	f.t.Helper()
	if code != want {
		f.t.Fatalf("exit %d, want %d\nstdout: %s\nstderr: %s", code, want, out, errOut)
	}
	for _, text := range texts {
		if !strings.Contains(out+errOut, text) {
			f.t.Fatalf("missing %q\nstdout: %s\nstderr: %s", text, out, errOut)
		}
	}
}

// package writes a release bundle with the real CLI slot and the given files.
func (f *fixture) bundle(name string, files map[string]string) string {
	f.t.Helper()
	files["bin/bezhands"] = "\x7fELFfake-cli"
	return f.raw(name, files)
}

func (f *fixture) raw(name string, files map[string]string) string {
	f.t.Helper()
	var buffer bytes.Buffer
	gzipWriter := gzip.NewWriter(&buffer)
	tarWriter := tar.NewWriter(gzipWriter)
	for path, content := range files {
		if err := tarWriter.WriteHeader(&tar.Header{Name: "./" + path, Mode: 0o755, Size: int64(len(content)), Typeflag: tar.TypeReg}); err != nil {
			f.t.Fatal(err)
		}
		if _, err := tarWriter.Write([]byte(content)); err != nil {
			f.t.Fatal(err)
		}
	}
	tarWriter.Close()
	gzipWriter.Close()
	path := filepath.Join(f.repo, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, buffer.Bytes(), 0o644); err != nil {
		f.t.Fatal(err)
	}
	return path
}

// publish records packages in the release matrix next to them.
func (f *fixture) publish(version int, packages ...string) {
	f.t.Helper()
	var artifacts []map[string]any
	for _, path := range packages {
		data, _ := os.ReadFile(path)
		sum := sha256.Sum256(data)
		artifacts = append(artifacts, map[string]any{"file": filepath.Base(path), "sha256": hex.EncodeToString(sum[:]), "size": len(data)})
	}
	matrix, _ := json.MarshalIndent(map[string]any{"schema": matrixSchema, "build_version": version, "git_commit": strings.Repeat("ab", 20), "artifacts": artifacts}, "", "  ")
	f.executable(filepath.Join(filepath.Dir(packages[0]), matrixName), string(matrix))
}

func (f *fixture) tamperMatrix(edit func(matrix map[string]any)) {
	f.t.Helper()
	var matrix map[string]any
	json.Unmarshal([]byte(f.read(filepath.Join(f.repo, matrixName))), &matrix)
	edit(matrix)
	data, _ := json.Marshal(matrix)
	f.executable(filepath.Join(f.repo, matrixName), string(data))
}

// healthServer answers /version like a running local Server.
func healthServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/version" {
			fmt.Fprint(w, `{"ok":true,"name":"gptadmin_hub"}`)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	return server
}

func portOf(server *httptest.Server) string {
	return fmt.Sprint(server.Listener.Addr().(*net.TCPAddr).Port)
}

func TestSilentSetupWithoutRoleRefusesAndChangesNothing(t *testing.T) {
	f := newFixture(t)
	pkg := f.bundle("bezhands-ubuntu-x64-full.tar.gz", map[string]string{"bin/gptadmin-node": "\x7fELFnode"})
	f.publish(1281, pkg)
	code, out, errOut := f.bezhands("", "setup", "--silent", "--pkg-all", pkg)
	f.expect(code, out, errOut, 2, "--role full or --role client")
	if _, err := os.Stat(f.home); !os.IsNotExist(err) {
		t.Fatalf("something was written under %s", f.home)
	}
	if f.calls() != "" {
		t.Fatalf("systemctl was called: %s", f.calls())
	}
}

func TestWizardCancelLeavesSystemUnchanged(t *testing.T) {
	for _, answer := range []string{"q\n", "\n", "1\n\n\nn\n"} {
		f := newFixture(t)
		pkg := f.bundle("bezhands-ubuntu-x64-full.tar.gz", map[string]string{"bin/gptadmin-node": "\x7fELFnode"})
		f.publish(1281, pkg)
		code, out, errOut := f.bezhands(answer, "setup", "--pkg-all", pkg)
		f.expect(code, out, errOut, 2, "ничего не изменено")
		if _, err := os.Stat(f.home); !os.IsNotExist(err) || f.calls() != "" {
			t.Fatalf("answer %q changed the system", answer)
		}
	}
}

func TestUpgradeMigratesLegacyFullUnitToBezHandsAlias(t *testing.T) {
	f := newFixture(t)
	server := healthServer(t)
	unitDir := filepath.Join(f.home, ".config", "systemd", "user")
	if err := os.MkdirAll(unitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(unitDir, legacyFullUnit), []byte("[Unit]\nDescription=old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pkg := f.bundle("bezhands-ubuntu-x64-full.tar.gz", map[string]string{"bin/gptadmin-node": "\x7fELFnode"})
	f.publish(1281, pkg)
	code, out, errOut := f.bezhands("", "setup", "--silent", "--role", "full", "--hub-port", portOf(server), "--pkg-all", pkg)
	f.expect(code, out, errOut, 0)
	if target, err := os.Readlink(filepath.Join(unitDir, legacyFullUnit)); err != nil || target != fullUnit {
		t.Fatalf("legacy unit alias = %q, %v", target, err)
	}
	if _, err := os.Stat(filepath.Join(unitDir, fullUnit)); err != nil {
		t.Fatalf("new full unit missing: %v", err)
	}
	if !strings.Contains(f.calls(), "stop "+legacyFullUnit) || !strings.Contains(f.calls(), "restart "+fullUnit) {
		t.Fatalf("legacy migration calls: %s", f.calls())
	}
}

func TestWizardFullStandaloneIsTheDefaultShape(t *testing.T) {
	f := newFixture(t)
	server := healthServer(t)
	pkg := f.bundle("bezhands-ubuntu-x64-full.tar.gz", map[string]string{"bin/gptadmin-node": "\x7fELFnode", "public/index.html": "hello"})
	f.publish(1281, pkg)
	code, out, errOut := f.bezhands("1\n\n\n\n", "setup", "--hub-port", portOf(server), "--pkg-all", pkg)
	f.expect(code, out, errOut, 0, "Full установлен", "Дальше:")
	env := f.env()
	local := "http://127.0.0.1:" + portOf(server)
	for key, want := range map[string]string{
		"GPTADMIN_INSTALL_ROLE": "node", "GPTADMIN_INSTALL_MODE": "user", "INSTALL_HUB": "true", "INSTALL_SHELLMCP": "false",
		"HUB_URL": local, "PUBLIC_ORIGIN": local, "MCP_RESOURCE": local, "HUB_PORT": portOf(server), "HUB_BIND": "127.0.0.1",
		"TUNNEL_MODE": "none", "FRP_ENABLE": "false", "CLOUDFLARE_TUNNEL_ENABLE": "false", "GPTADMIN_AUTO_UPDATE": "true",
		"GPTADMIN_PUBLIC_DIR": filepath.Join(f.home, "public"), "GPTADMIN_SLOT_BROWSER_USE": "inherit", "SHELLMCP_SELF_REPAIR_DISABLE": "1",
	} {
		if env[key] != want {
			t.Errorf("%s = %q, want %q", key, env[key], want)
		}
	}
	if _, ok := env["HUB_PUBLIC_URL"]; ok || len(env["ADMIN_PASSWORD"]) != 32 || len(env["OAUTH_CLIENT_SECRET"]) != 64 {
		t.Errorf("unexpected public url or secrets: %v", env)
	}
	unit := f.read(filepath.Join(f.home, ".config", "systemd", "user", hubUnit))
	if target, err := os.Readlink(filepath.Join(f.home, ".config", "systemd", "user", legacyFullUnit)); err != nil || target != fullUnit {
		t.Errorf("full compatibility alias: %q %v", target, err)
	}
	for _, want := range []string{"ExecStart=" + filepath.Join(f.home, "bin", "gptadmin-node"), "EnvironmentFile=" + filepath.Join(f.config, "gptadmin.env"), "WantedBy=default.target"} {
		if !strings.Contains(unit, want) {
			t.Errorf("hub unit lacks %q", want)
		}
	}
	if update := f.read(filepath.Join(f.home, ".config", "systemd", "user", updateUnit)); !strings.Contains(update, f.cli+" --user update --auto --trigger server") {
		t.Errorf("update unit: %s", update)
	}
	if f.read(filepath.Join(f.home, "bin", "gptadmin-node")) != "\x7fELFnode" || f.read(filepath.Join(f.home, "public", "index.html")) != "hello" || !isELF(f.cli) {
		t.Error("program files were not placed")
	}
	if info, _ := os.Stat(filepath.Join(f.config, "gptadmin.env")); info.Mode().Perm() != 0o600 {
		t.Errorf("env mode %v", info.Mode())
	}
	if marker := readBuildMarker(filepath.Join(f.home, "gptadmin_installed_build.json")); marker.BuildVersion != 1281 {
		t.Errorf("marker %+v", marker)
	}
	for _, call := range []string{"enable bezhands-full.service", "restart bezhands-full.service", "daemon-reload", "enable --now bezhands-update.timer"} {
		if !strings.Contains(f.calls(), call) {
			t.Errorf("systemctl call missing: %s", call)
		}
	}
	if strings.Contains(f.calls(), "loginctl enable-linger") {
		t.Errorf("linger was already on: %s", f.calls())
	}
}

func TestWizardClientAsksForTheServer(t *testing.T) {
	f := newFixture(t)
	pkg := f.bundle("bezhands-ubuntu-x64-client.tar.gz", map[string]string{"bin/shellmcp": "\x7fELFshell"})
	f.publish(1281, pkg)
	code, out, errOut := f.bezhands("2\nnot-an-address\nhttps://Hub.Example/\n\n", "setup", "--pkg-shellmcp", pkg)
	f.expect(code, out, errOut, 0, "Client установлен", "Запрос на подключение отправлен", "не адрес")
	env := f.env()
	for key, want := range map[string]string{
		"GPTADMIN_INSTALL_ROLE": "executor", "INSTALL_HUB": "false", "INSTALL_SHELLMCP": "true",
		"HUB_URL": "https://hub.example", "QUEUE_URL": "https://hub.example/queue", "PUBLIC_ORIGIN": "https://hub.example",
		"SHELLMCP_TRANSPORT": "polling", "SHELLMCP_QUEUE": "1", "SHELLMCP_UPDATE_MANIFEST_URL": "https://hub.example/artifacts/shellmcp.json",
		"SHELLMCP_SERVICE_SCOPE": "user", "FRP_ENABLE": "false",
	} {
		if env[key] != want {
			t.Errorf("%s = %q, want %q", key, env[key], want)
		}
	}
	if _, ok := env["ADMIN_PASSWORD"]; ok {
		t.Error("Client must not hold Server credentials")
	}
	if _, err := os.Stat(filepath.Join(f.home, ".config", "systemd", "user", shellmcpUnit)); err != nil {
		t.Error("shellmcp unit missing")
	}
	if target, err := os.Readlink(filepath.Join(f.home, ".config", "systemd", "user", legacyClientUnit)); err != nil || target != clientUnit {
		t.Errorf("client compatibility alias: %q %v", target, err)
	}
	if _, err := os.Stat(filepath.Join(f.home, ".config", "systemd", "user", hubUnit)); !os.IsNotExist(err) || !strings.Contains(f.calls(), "restart bezhands-client.service") {
		t.Error("Client must run shellmcp.service only")
	}
	if !strings.Contains(f.read(filepath.Join(f.home, ".config", "systemd", "user", shellmcpUnit)), "ExecStart="+filepath.Join(f.home, "bin", "shellmcp")) {
		t.Error("shellmcp unit text")
	}
}

func TestWizardFullOwnDomainAndJoin(t *testing.T) {
	f := newFixture(t)
	server := healthServer(t)
	pkg := f.bundle("bezhands-ubuntu-x64-full.tar.gz", map[string]string{"bin/gptadmin-node": "\x7fELFnode"})
	f.publish(1281, pkg)
	code, out, errOut := f.bezhands("1\ny\ny\nhttps://my.example\n\n", "setup", "--hub-port", portOf(server), "--pkg-all", pkg)
	f.expect(code, out, errOut, 0, "Подключение к существующей сети", "my.example")
	env := f.env()
	if env["HUB_URL"] != "https://my.example" || env["HUB_PUBLIC_URL"] != "https://my.example" || env["TUNNEL_MODE"] != "none" || env["FRP_ENABLE"] != "false" {
		t.Errorf("own domain shape: %v", env)
	}
	if !strings.Contains(out, "Владелец сети должен разрешить") {
		t.Errorf("join must name the missing step: %s", out)
	}
}

func TestSilentInstallFromEnvironment(t *testing.T) {
	f := newFixture(t)
	pkg := f.bundle("bezhands-ubuntu-x64-client.tar.gz", map[string]string{"bin/shellmcp": "\x7fELFshell"})
	f.publish(1281, pkg)
	t.Setenv("GPTADMIN_INSTALL_ROLE", "client")
	t.Setenv("GPTADMIN_SETUP_HUB_URL", "https://hub.example")
	code, out, errOut := f.bezhands("", "setup", "--silent", "--pkg-shellmcp", pkg)
	f.expect(code, out, errOut, 0)
	if f.env()["GPTADMIN_INSTALL_ROLE"] != "executor" {
		t.Error("role from environment not honoured")
	}
	t.Setenv("GPTADMIN_SETUP_HUB_URL", "")
	code, out, errOut = f.bezhands("", "setup", "--silent", "--role", "full", "--pkg-all", pkg)
	f.expect(code, out, errOut, 2, "already Client")
}

func TestInstallLinkGrantsOnceAndRefusesForeignLinks(t *testing.T) {
	f := newFixture(t)
	pkg := f.bundle("bezhands-ubuntu-x64-client.tar.gz", map[string]string{"bin/shellmcp": "\x7fELFshell"})
	f.publish(1281, pkg)
	used := false
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if used {
			http.Error(w, `{"detail":"link expired or revoked"}`, 410)
			return
		}
		used = true
		fmt.Fprintf(w, `{"mcp_url":%q,"access_token":"device-token"}`, server.URL+"/mcp")
	}))
	t.Cleanup(server.Close)
	link := server.URL + "/bootstrap/abc." + strings.Repeat("s", 43)
	code, out, errOut := f.bezhands("", "setup", "--silent", "--role", "client", "--install-link", link, "--pkg-shellmcp", pkg)
	f.expect(code, out, errOut, 0, "заранее одобрено")
	if f.read(filepath.Join(f.config, "mcp-relay.token")) != "device-token\n" || f.env()["HUB_URL"] != server.URL || strings.Contains(out+errOut, "device-token") {
		t.Error("device grant must be stored once, never printed")
	}
	code, out, errOut = f.bezhands("", "setup", "--silent", "--role", "client", "--install-link", link, "--pkg-shellmcp", pkg)
	f.expect(code, out, errOut, 0, "уже хранится разрешение")

	foreign := newFixture(t)
	otherUsed := false // a real link is single-use: the refused fetch consumed it all the same
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if otherUsed {
			http.NotFound(w, r)
			return
		}
		otherUsed = true
		fmt.Fprint(w, `{"mcp_url":"https://elsewhere.example/mcp","access_token":"stolen"}`)
	}))
	t.Cleanup(other.Close)
	code, out, errOut = foreign.bezhands("", "setup", "--silent", "--role", "client", "--install-link", other.URL+"/bootstrap/abc."+strings.Repeat("s", 43), "--pkg-shellmcp", pkg)
	foreign.expect(code, out, errOut, 1, "другим Server")
	if _, err := os.Stat(foreign.config); !os.IsNotExist(err) {
		t.Error("a foreign link must grant nothing")
	}
	code, out, errOut = foreign.bezhands("", "setup", "--silent", "--role", "client", "--install-link", other.URL+"/bootstrap/abc."+strings.Repeat("s", 43), "--pkg-shellmcp", pkg)
	foreign.expect(code, out, errOut, 1, "HTTP 404")
}

func TestUnverifiedPackageIsRefused(t *testing.T) {
	f := newFixture(t)
	pkg := f.bundle("bezhands-ubuntu-x64-full.tar.gz", map[string]string{"bin/gptadmin-node": "\x7fELFnode"})
	f.publish(1281, pkg)
	f.tamperMatrix(func(matrix map[string]any) {
		matrix["artifacts"].([]any)[0].(map[string]any)["sha256"] = strings.Repeat("0", 64)
	})
	code, out, errOut := f.bezhands("", "setup", "--silent", "--role", "full", "--pkg-all", pkg)
	f.expect(code, out, errOut, 1, "SHA-256 mismatch")
	f.tamperMatrix(func(matrix map[string]any) { matrix["artifacts"].([]any)[0].(map[string]any)["file"] = "other.tar.gz" })
	code, out, errOut = f.bezhands("", "setup", "--silent", "--role", "full", "--pkg-all", pkg)
	f.expect(code, out, errOut, 1, "no verified entry")
	f.tamperMatrix(func(matrix map[string]any) { delete(matrix, "git_commit") })
	code, out, errOut = f.bezhands("", "setup", "--silent", "--role", "full", "--pkg-all", pkg)
	f.expect(code, out, errOut, 1, "invalid release matrix")
	if _, err := os.Stat(f.home); !os.IsNotExist(err) || f.calls() != "" {
		t.Fatal("a refused package must leave no trace")
	}

	t.Run("user scope takes back the directories it created", func(t *testing.T) {
		f := newFixture(t)
		pkg := f.bundle("bezhands-ubuntu-x64-full.tar.gz", map[string]string{"bin/gptadmin-node": "\x7fELFnode"})
		f.publish(1281, pkg)
		f.tamperMatrix(func(matrix map[string]any) {
			matrix["artifacts"].([]any)[0].(map[string]any)["sha256"] = strings.Repeat("0", 64)
		})
		t.Setenv("GPTADMIN_HOME", "") // the default user layout: <home>/.local/share/gptadmin
		code, out, errOut := f.bezhands("", "setup", "--user", "--silent", "--role", "full", "--pkg-all", pkg)
		f.expect(code, out, errOut, 1, "SHA-256 mismatch")
		if _, err := os.Stat(filepath.Join(f.home, ".local")); !os.IsNotExist(err) {
			t.Fatal("a refused package must leave no empty skeleton in the user scope")
		}
	})
}

func TestIncompleteOrUnsafePackageIsRefused(t *testing.T) {
	f := newFixture(t)
	noCLI := f.raw("no-cli.tar.gz", map[string]string{"bin/shellmcp": "\x7fELFshell"})
	pythonOnly := f.raw("python-only.tar.gz", map[string]string{"cli/gptadmin.py": "#!/usr/bin/env python3"})
	f.publish(1281, noCLI, pythonOnly)
	for _, pkg := range []string{noCLI, pythonOnly} {
		code, out, errOut := f.bezhands("", "setup", "--silent", "--role", "client", "--hub-url", "https://hub.example", "--pkg-shellmcp", pkg)
		f.expect(code, out, errOut, 1, "no native bin/")
	}
	evil := f.bundle("bezhands-ubuntu-x64-client.tar.gz", map[string]string{"bin/shellmcp": "\x7fELFshell", "../../evil": "x"})
	f.publish(1281, evil)
	code, out, errOut := f.bezhands("", "setup", "--silent", "--role", "client", "--hub-url", "https://hub.example", "--pkg-shellmcp", evil)
	f.expect(code, out, errOut, 1, "unsafe member path")
	if _, err := os.Stat(filepath.Join(f.root, "evil")); !os.IsNotExist(err) {
		t.Fatal("package wrote outside its directory")
	}
}

func TestUpdateReplacesFilesAndKeepsChoices(t *testing.T) {
	f := newFixture(t)
	server := healthServer(t)
	v1 := f.bundle("full-v1.tar.gz", map[string]string{"bin/gptadmin-node": "\x7fELFv1", "public/index.html": "one"})
	v2 := f.bundle("full-v2.tar.gz", map[string]string{"bin/gptadmin-node": "\x7fELFv2", "public/index.html": "two"})
	f.publish(1282, v1, v2)
	code, out, errOut := f.bezhands("", "setup", "--silent", "--role", "full", "--hub-port", portOf(server), "--pkg-all", v1)
	f.expect(code, out, errOut, 0)
	before := f.env()
	code, out, errOut = f.bezhands("", "update", "--auto", "--trigger", "timer", "--pkg-hub", v2)
	f.expect(code, out, errOut, 0, "обновлён: v1282")
	after := f.env()
	for key, value := range before {
		if after[key] != value {
			t.Errorf("update changed %s", key)
		}
	}
	if f.read(filepath.Join(f.home, "bin", "gptadmin-node")) != "\x7fELFv2" || f.read(filepath.Join(f.home, "public", "index.html")) != "two" {
		t.Error("files were not replaced")
	}
	t.Setenv("GPTADMIN_AUTO_UPDATE", "false")
	if code, _, _ := f.bezhands("", "update", "--auto"); code != 0 {
		t.Error("auto-update switch off must skip quietly")
	}
}

func TestFailedStartRollsBackToTheWorkingVersion(t *testing.T) {
	f := newFixture(t)
	server := healthServer(t)
	v1 := f.bundle("full-v1.tar.gz", map[string]string{"bin/gptadmin-node": "\x7fELFv1", "public/index.html": "one"})
	v2 := f.bundle("full-v2.tar.gz", map[string]string{"bin/gptadmin-node": "\x7fELFv2", "public/index.html": "two"})
	f.publish(1282, v1, v2)
	code, out, errOut := f.bezhands("", "setup", "--silent", "--role", "full", "--hub-port", portOf(server), "--pkg-all", v1)
	f.expect(code, out, errOut, 0)
	server.Close()
	code, out, errOut = f.bezhands("", "update", "--pkg-hub", v2)
	f.expect(code, out, errOut, 1, "health check failed", "Откатено")
	if f.read(filepath.Join(f.home, "bin", "gptadmin-node")) != "\x7fELFv1" || f.read(filepath.Join(f.home, "public", "index.html")) != "one" {
		t.Error("rollback did not restore the working files")
	}
	if marker := readBuildMarker(filepath.Join(f.home, "gptadmin_installed_build.json")); marker.BuildVersion != 1282 || marker.PackageURL != v1 {
		t.Errorf("marker after rollback: %+v", marker)
	}
	if !strings.Contains(f.calls(), "start gptadmin-hub.service") {
		t.Errorf("the previous service was not restarted: %s", f.calls())
	}
}

func TestLegacyInstallUpdatesInPlaceAndGetsItsRole(t *testing.T) {
	f := newFixture(t)
	server := healthServer(t)
	pkg := f.bundle("full.tar.gz", map[string]string{"bin/gptadmin-node": "\x7fELFnode"})
	f.publish(1281, pkg)
	os.MkdirAll(f.config, 0o700)
	f.executable(filepath.Join(f.config, "gptadmin.env"), "INSTALL_HUB=true\nINSTALL_SHELLMCP=false\nHUB_PORT="+portOf(server)+"\nADMIN_PASSWORD=keepme\nHUB_URL=http://127.0.0.1:"+portOf(server)+"\n")
	code, out, errOut := f.bezhands("", "update", "--pkg-hub", pkg)
	f.expect(code, out, errOut, 0)
	env := f.env()
	if env["GPTADMIN_INSTALL_ROLE"] != "node" || env["ADMIN_PASSWORD"] != "keepme" || env["HUB_PORT"] != portOf(server) {
		t.Errorf("legacy choices lost: %v", env)
	}
}

func TestStatusReportsRoleServiceAndDevice(t *testing.T) {
	f := newFixture(t)
	if code, _, errOut := f.bezhands("", "status"); code != 1 || !strings.Contains(errOut, "not found") {
		t.Fatalf("status on a clean host: %d %s", code, errOut)
	}
	pkg := f.bundle("bezhands-ubuntu-x64-client.tar.gz", map[string]string{"bin/shellmcp": "\x7fELFshell"})
	f.publish(1281, pkg)
	code, out, errOut := f.bezhands("", "setup", "--silent", "--role", "client", "--hub-url", "https://hub.example", "--pkg-shellmcp", pkg)
	f.expect(code, out, errOut, 0)
	f.executable(filepath.Join(f.config, "shellmcp_identity.json"), `{"name":"pi","fingerprint":"AB:CD"}`)
	code, out, errOut = f.bezhands("", "status", "--json")
	f.expect(code, out, errOut, 0)
	var report statusReport
	if err := json.Unmarshal([]byte(out), &report); err != nil || report.Role != "Client" || report.Unit != "bezhands-client.service" || report.State != "active" || report.Fingerprint != "AB:CD" || report.Version != 1281 {
		t.Fatalf("report %+v (%v)", report, err)
	}
	t.Setenv("SYSTEMCTL_STATE", "failed")
	if code, out, _ := f.bezhands("", "status"); code != 1 || !strings.Contains(out, "failed") {
		t.Fatalf("status must fail when the service is down: %d %s", code, out)
	}
}

func TestUnknownCommandGoesToThePythonCLI(t *testing.T) {
	f := newFixture(t)
	code, _, errOut := f.bezhands("", "tokens")
	if code != 2 || !strings.Contains(errOut, "unknown command") {
		t.Fatalf("no fallback without the Python CLI: %d %s", code, errOut)
	}
	f.executable(filepath.Join(f.home, "cli", "gptadmin.py"), "import sys\nprint('PY', *sys.argv[1:])\n")
	code, out, errOut := f.bezhands("", "--user", "tokens", "--check")
	f.expect(code, out, errOut, 0, "PY --user tokens --check")
}
