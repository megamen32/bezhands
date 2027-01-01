package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

var buildVersion, gitCommit = "dev", "unknown"

const helpCommands = `  bezhands setup [--role full|client] [--silent] [--hub-url URL] [--public-url URL]
                 [--install-link URL] [--system|--user]
  bezhands setup --join --hub-url HTTPS_ORIGIN --name NAME [--silent] [--system|--user]
  bezhands status [--json] [--system|--user]
  bezhands update [--auto] [--force] [--trigger timer|server] [--system|--user]
  bezhands version`

func installHelp(lang installLanguage) string {
	return lang.text("BezHands installs, configures, starts, and updates the hub and client.", "BezHands устанавливает, настраивает, запускает и обновляет хаб и клиент.") + "\n\n" +
		helpCommands + "\n\n" + lang.text(
		"Roles: full installs the hub and client on this machine; client connects to an existing hub. Other commands (tokens, port, mcp, uninstall, …) use the Python CLI shipped with full, if installed.",
		"Роли: full устанавливает на этой машине хаб и клиент; клиент подключается к существующему хабу. Остальные команды (tokens, port, mcp, uninstall и другие) выполняет интерфейс командной строки на Python из комплекта full, если он установлен.",
	)
}

func main() {
	releaseRepo = strings.TrimRight(envOr("GPTADMIN_RELEASES_URL", releaseRepo), "/")
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// run dispatches one command. The scope flag is accepted in any position, as
// the systemd units pass it; an unknown command goes to the Python CLI of a
// Full installation.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	scope := ""
	rest := make([]string, 0, len(args))
	for _, arg := range args {
		switch arg {
		case "--system":
			scope = "system"
		case "--user":
			scope = "user"
		default:
			rest = append(rest, arg)
		}
	}
	if len(rest) == 0 {
		fmt.Fprintln(stderr, installHelp(systemInstallLanguage()))
		return 2
	}
	switch rest[0] {
	case "version", "--version", "-v":
		fmt.Fprintf(stdout, "bezhands %s (%s, %s/%s)\n", buildVersion, gitCommit, runtime.GOOS, runtime.GOARCH)
		return 0
	case "help", "--help", "-h":
		fmt.Fprintln(stdout, installHelp(systemInstallLanguage()))
		return 0
	}
	l, err := newLayout(scope)
	if err != nil {
		return usageError(stderr, err)
	}
	switch rest[0] {
	case "setup":
		return cmdSetup(l, rest[1:], stdin, stdout, stderr)
	case "status":
		return cmdStatus(l, rest[1:], stdout, stderr)
	case "update":
		return cmdUpdate(l, rest[1:], stdout, stderr)
	}
	return pythonFallback(l, rest, stdin, stdout, stderr)
}

// pythonFallback hands the command to the Python CLI shipped with Full.
func pythonFallback(l layout, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	script := filepath.Join(l.home, "cli", "gptadmin.py")
	if _, err := os.Stat(script); err != nil {
		return usageError(stderr, fmt.Errorf("unknown command %q; %s", args[0], "see: bezhands help"))
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		return failure(stderr, errors.New("this command needs the Python CLI: install python3"))
	}
	full := append([]string{"--" + l.scope}, args...)
	cmd := exec.Command(python, append([]string{script}, full...)...)
	cmd.Env = append(os.Environ(), "GPTADMIN_INSTALL_MODE="+l.scope)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode()
		}
		return failure(stderr, err)
	}
	return 0
}

func usageError(stderr io.Writer, err error) int {
	fmt.Fprintf(stderr, "ОШИБКА: %v\n", err)
	return 2
}

func failure(stderr io.Writer, err error) int {
	fmt.Fprintf(stderr, "ОШИБКА: %v\n", err)
	return 1
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
