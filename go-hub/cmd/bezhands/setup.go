package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

// setupOptions is what the flags and the wizard decided before any write.
type setupOptions struct {
	language    installLanguage
	silent      bool
	auto        bool   // update run by the timer or the Server
	force       bool   // update: reinstall even when current
	update      bool   // refresh an existing installation: its choices are kept
	role        string // node (Full) or executor (Client)
	hubURL      string // Client or Full request: the existing Server
	publicURL   string // Full: own HTTPS address in front of the Server
	join        bool   // Full: request admission without starting a Server
	joinName    string // Full: requested name visible to the owner
	installLink string // Client: one-time link issued by the Server
	hubPort     string
	pkgAll      string
	pkgHub      string
	pkgShellmcp string
}

var (
	errCancelled  = errors.New("cancelled")
	bootstrapLink = regexp.MustCompile(`^/bootstrap/[A-Za-z0-9_-]+\.[A-Za-z0-9_-]{43}/?$`)
	hubAuthKeys   = []string{"ADMIN_PASSWORD", "OAUTH_CLIENT_SECRET", "CTL_TOKEN", "MCP_RELAY_ENROLLMENT_PASSWORD"}
)

func parseSetup(args []string) (setupOptions, error) {
	var o setupOptions
	flags := flag.NewFlagSet("setup", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.BoolVar(&o.silent, "silent", false, "no questions: the role and the Server address must be given")
	flags.StringVar(&o.role, "role", "", "full or client")
	flags.StringVar(&o.hubURL, "hub-url", "", "Client or Full --join: address of the existing Server")
	flags.StringVar(&o.publicURL, "public-url", "", "Full: own HTTPS address that forwards to the Server")
	flags.BoolVar(&o.join, "join", false, "Full: request admission to an existing network")
	flags.StringVar(&o.joinName, "name", "", "Full --join: name visible to the network owner")
	flags.StringVar(&o.installLink, "install-link", "", "Client: one-time install link from the Server")
	flags.StringVar(&o.hubPort, "hub-port", "", "Full: local port of the Server")
	flags.StringVar(&o.pkgAll, "pkg-all", "", "Full release bundle")
	flags.StringVar(&o.pkgHub, "pkg-hub", "", "Full release bundle")
	flags.StringVar(&o.pkgShellmcp, "pkg-shellmcp", "", "Client release bundle")
	if err := flags.Parse(args); err != nil {
		return o, errors.New("invalid setup arguments (see: bezhands help)")
	}
	if flags.NArg() > 0 {
		return o, fmt.Errorf("unknown setup argument: %s", flags.Arg(0))
	}
	return o, nil
}

func randomHex(count int) string {
	buffer := make([]byte, count)
	if _, err := rand.Read(buffer); err != nil {
		panic(err)
	}
	return hex.EncodeToString(buffer)
}

// canonicalURL normalizes an address the way the hub publishes its origin.
func canonicalURL(value string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil {
		return "", fmt.Errorf("%q is not an http(s) address", value)
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	parsed.RawQuery, parsed.Fragment = "", ""
	return strings.ToLower(parsed.Scheme+"://"+parsed.Host) + parsed.Path, nil
}

func cmdSetup(l layout, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	o, err := parseSetup(args)
	o.language = systemInstallLanguage()
	if err != nil {
		return usageError(stderr, err)
	}
	if err := l.requireRoot(); err != nil {
		return failure(stderr, err)
	}
	env := readEnv(l.envFile())
	a := &answers{bufio.NewScanner(stdin)}
	role, err := chooseRole(env, &o, a, stdout)
	if errors.Is(err, errCancelled) {
		fmt.Fprintln(stdout, o.language.text("Installation canceled. No changes were made.", "Установка отменена: ничего не изменено."))
		return 2
	}
	if err != nil {
		return usageError(stderr, err)
	}
	if !o.silent {
		switch wizard(a, stdout, l, env, &o) {
		case wizardCancelled:
			fmt.Fprintln(stdout, o.language.text("Installation canceled. No changes were made.", "Установка отменена: ничего не изменено."))
			return 2
		case wizardFailed:
			return usageError(stderr, errors.New("setup could not read an answer; use --silent with explicit flags"))
		}
	}
	if err := completeOptions(env, &o); err != nil {
		return usageError(stderr, err)
	}
	if o.join {
		if err := sendFullRequest(l, o.hubURL, o.joinName, stdout); err != nil {
			return failure(stderr, err)
		}
		return 0
	}
	fmt.Fprintf(stdout, o.language.text("=== Installing BezHands %s ===\nMode: %s  program: %s  configuration: %s\n", "=== Установка BezHands %s ===\nРежим: %s  программа: %s  настройки: %s\n"), o.language.role(role), l.scope, l.home, l.configDir)
	if o.installLink != "" {
		if err := useInstallLink(l, &o, stdout); err != nil {
			return failure(stderr, err)
		}
	}
	if err := installRole(l, env, &o, stdout); err != nil {
		return failure(stderr, err)
	}
	printNextSteps(l, env, &o, stdout)
	return 0
}

// chooseRole settles the role: an explicit request wins, an installed role is
// kept, and a fresh silent install refuses to guess.
func chooseRole(env map[string]string, o *setupOptions, a *answers, stdout io.Writer) (string, error) {
	saved := savedRole(env)
	requested := o.role
	if requested == "" {
		if o.join {
			requested = "full"
		} else {
			requested = strings.TrimSpace(os.Getenv("GPTADMIN_INSTALL_ROLE"))
		}
	}
	if requested != "" {
		role, err := roleOf(requested)
		if err != nil {
			return "", err
		}
		if saved != "" && saved != role {
			return "", fmt.Errorf("this installation is already %s; changing the role needs a migration", roleName(saved))
		}
		if o.join && role != "node" {
			return "", errors.New("--join applies to Full only")
		}
		o.role = role
		return role, nil
	}
	if saved != "" {
		o.role = saved
		return saved, nil
	}
	if role := legacyRole(env); role != "" {
		o.role = role
		return role, nil
	}
	if env["INSTALL_HUB"] != "" || env["INSTALL_SHELLMCP"] != "" {
		return "", errors.New("this legacy split installation has no role; update it with the Python CLI (python3 cli/gptadmin.py update)")
	}
	if o.silent {
		return "", errors.New("non-interactive setup requires --role full or --role client")
	}
	role, err := askRole(a, stdout, o.language)
	o.role = role
	return role, err
}

// savedRole is the role this installation already has, whatever spelling the
// env file uses; a 1279/1280 installation is read from its switches.
func savedRole(env map[string]string) string {
	if role, err := roleOf(env["GPTADMIN_INSTALL_ROLE"]); err == nil {
		return role
	}
	return legacyRole(env)
}

// legacyRole reads the role of a 1279/1280 installation from its switches.
func legacyRole(env map[string]string) string {
	hub, shell := env["INSTALL_HUB"] == "true", env["INSTALL_SHELLMCP"] == "true"
	switch {
	case hub && !shell:
		return "node"
	case shell && !hub:
		return "executor"
	}
	return ""
}

// completeOptions validates what the role needs before anything is written.
func completeOptions(env map[string]string, o *setupOptions) error {
	o.hubURL = firstNonEmpty(o.hubURL, os.Getenv("GPTADMIN_SETUP_HUB_URL"))
	o.installLink = firstNonEmpty(o.installLink, os.Getenv("GPTADMIN_INSTALL_LINK"))
	o.publicURL = firstNonEmpty(o.publicURL, os.Getenv("GPTADMIN_PUBLIC_URL"))
	o.hubPort = firstNonEmpty(envOr("GPTADMIN_HUB_PORT", o.hubPort), env["HUB_PORT"], "9001")
	if _, _, err := net.SplitHostPort("127.0.0.1:" + o.hubPort); err != nil || atoi(o.hubPort) < 1 {
		return fmt.Errorf("invalid Server port %q", o.hubPort)
	}
	if o.update {
		if o.role == "executor" && env["HUB_URL"] == "" {
			return errors.New("Client installation has no Server address")
		}
		return nil
	}
	var err error
	if o.join {
		if o.role != "node" || o.publicURL != "" || o.installLink != "" || o.pkgAll != "" || o.pkgHub != "" || o.pkgShellmcp != "" {
			return errors.New("--join only requests Full admission; do not combine it with installation or publication options")
		}
		if !fullRequestName.MatchString(o.joinName) {
			return errors.New("--join needs --name (1–64 lowercase letters, digits, dots, underscores or hyphens; starts with a letter or digit)")
		}
		o.hubURL, err = fullRequestOrigin(o.hubURL)
		return err
	}
	if o.joinName != "" {
		return errors.New("--name applies only to Full --join")
	}
	if o.role == "executor" && o.hubURL == "" && o.installLink == "" {
		if o.hubURL = firstNonEmpty(env["HUB_URL"]); o.hubURL == "" {
			return errors.New("Client needs the address of the existing Server: --hub-url https://...")
		}
	}
	if o.hubURL != "" {
		if o.hubURL, err = canonicalURL(o.hubURL); err != nil {
			return err
		}
	}
	if o.publicURL != "" {
		if o.role != "node" {
			return errors.New("--public-url applies to Full only")
		}
		if o.publicURL, err = canonicalURL(o.publicURL); err != nil {
			return err
		}
	}
	if o.installLink != "" && o.role != "executor" {
		return errors.New("--install-link applies to Client only")
	}
	return nil
}

// useInstallLink turns a single-use install link into the Server address and
// the device grant it carries. A used, expired or foreign link grants nothing;
// a grant already stored on this machine is kept and the link left unused.
func useInstallLink(l layout, o *setupOptions, stdout io.Writer) error {
	if _, err := os.Stat(l.tokenFile()); err == nil {
		fmt.Fprintln(stdout, o.language.text("This device already has an access grant. The installation link was not used.", "На этом устройстве уже хранится разрешение: ссылка установки не используется."))
		return nil
	}
	parsed, err := url.Parse(strings.TrimSpace(o.installLink))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || !bootstrapLink.MatchString(parsed.Path) {
		return errors.New("install link must look like https://<Server>/bootstrap/<id>.<secret>")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/") + "/config.json"
	parsed.RawQuery, parsed.Fragment = "", ""
	client := &http.Client{Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Get(parsed.String())
	if err != nil {
		return fmt.Errorf("install link unreachable: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return fmt.Errorf("install link is invalid, expired, revoked or already used (HTTP %d)", response.StatusCode)
	}
	var config struct {
		MCPURL      string `json:"mcp_url"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&config); err != nil || config.AccessToken == "" || strings.ContainsAny(config.AccessToken, " \t\r\n") {
		return errors.New("install link returned no usable device grant")
	}
	origin := parsed.Scheme + "://" + parsed.Host
	if hub, err := url.Parse(config.MCPURL); err != nil || hub.Scheme+"://"+hub.Host != origin {
		return errors.New(o.language.text("The installation link was issued by a different hub. The device grant was not accepted.", "Ссылка установки выдана другим хабом. Разрешение устройства не принято."))
	}
	if o.hubURL != "" && o.hubURL != origin {
		return errors.New("--hub-url differs from the Server named by the install link")
	}
	o.hubURL = origin
	if err := writeFileAtomic(l.tokenFile(), []byte(config.AccessToken+"\n"), 0o600); err != nil {
		return err
	}
	fmt.Fprintln(stdout, o.language.text("One-time installation link accepted. The hub owner has already approved this device.", "Одноразовая ссылка принята: устройство заранее одобрено владельцем хаба."))
	return nil
}

func isELF(path string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	magic := make([]byte, 4)
	_, err = io.ReadFull(file, magic)
	return err == nil && bytes.Equal(magic, []byte("\x7fELF"))
}
