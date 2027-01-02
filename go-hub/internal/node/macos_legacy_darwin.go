//go:build darwin

package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/megamen32/gptadmin/go-hub/internal/hub"
	shell "github.com/megamen32/gptadmin/go-shellmcp/runtime"
	"github.com/megamen32/gptadmin/go-shellmcp/workerstorage"
)

const rootClientRemoval = `sudo sh -c 'p=/Library/LaunchDaemons/com.gptadmin.shellmcp.plist; launchctl disable system/com.gptadmin.shellmcp && { launchctl bootout system/com.gptadmin.shellmcp || ! launchctl print system/com.gptadmin.shellmcp >/dev/null 2>&1; } && { [ ! -e "$p" ] || { mv -n "$p" "$p.disabled" && [ ! -e "$p" ]; }; }'`

var legacyLabels = [...]string{"com.gptadmin.auto-update", "com.gptadmin.hub", "com.gptadmin.shellmcp"}

type legacyDecision struct {
	root, owned, busy, ready bool
	client, seed, origin     string
}

func legacyBlocker(o legacyDecision) string {
	switch {
	case o.root:
		return "root LaunchDaemon; retire it explicitly: " + rootClientRemoval
	case !o.owned:
		return "cannot verify the legacy client belongs to this user"
	case !sameLegacyHub(o.client, o.seed) && !sameLegacyHub(o.client, o.origin):
		return "different hub (or missing HUB_URL)"
	case o.busy:
		return "worker directories are not empty"
	case !o.ready:
		return "full is not ready (hub connection or command admission unavailable)"
	}
	return ""
}

func sameLegacyHub(a, b string) bool {
	a, b = strings.TrimRight(a, "/"), strings.TrimRight(b, "/")
	return a != "" && a == b
}

type legacyPaths struct {
	etc, install, agents, archiveRoot string
}

// StartLegacyClientRetirement schedules reversible cleanup for a native macOS Full.
func StartLegacyClientRetirement(ctx context.Context, cfg hub.Config, execCfg shell.Config, router *hub.Server, executor *shell.Server, name string) func() {
	home, err := os.UserHomeDir()
	if err != nil || os.Geteuid() == 0 || !filepath.IsAbs(home) {
		return func() {}
	}
	home, err = filepath.EvalSymlinks(home)
	if err != nil {
		return func() {}
	}
	p := legacyPaths{
		etc: filepath.Join(home, ".config", "gptadmin"), install: filepath.Join(home, ".local", "share", "gptadmin"),
		agents: filepath.Join(home, "Library", "LaunchAgents"), archiveRoot: filepath.Dir(cfg.ConfigDir),
	}
	if filepath.Clean(cfg.ConfigDir) != filepath.Join(home, "Library", "Application Support", "GPTAdmin", "Node", "config") ||
		!legacyOwnedPath(cfg.ConfigDir, true) ||
		belowLegacyPath(execCfg.IdentityDir, p) || belowLegacyPath(execCfg.MCPConfig, p) ||
		belowLegacyPath(execCfg.SpillDir, p) || belowLegacyPath(execCfg.OutboxDir, p) {
		return func() {}
	}
	started := time.Now()
	probe := &http.Client{Timeout: time.Second, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	ready := func() bool {
		if ctx.Err() != nil || !router.LegacyClientReplacementReady(name, started, time.Now()) {
			return false
		}
		res, err := probe.Get(execCfg.HubURL + "/healthz")
		if err != nil {
			return false
		}
		res.Body.Close()
		return res.StatusCode == http.StatusOK
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		seen := map[string]bool{}
		for ctx.Err() == nil {
			finished, reason := tryLegacyRetirement(ctx, p, cfg, executor, ready)
			if reason != "" && !seen[reason] {
				log.Printf("macOS full: %s", reason)
				seen[reason] = true
			}
			if finished {
				return
			}
			select {
			case <-ctx.Done():
			case <-time.After(legacyRetryDelay(time.Since(started))):
			}
		}
	}()
	return func() { cancel(); <-done }
}

func legacyRetryDelay(uptime time.Duration) time.Duration {
	if uptime < 2*time.Minute {
		return 5 * time.Second
	}
	return 10 * time.Minute
}

func tryLegacyRetirement(ctx context.Context, p legacyPaths, cfg hub.Config, executor *shell.Server, ready func() bool) (bool, string) {
	shellPlist := filepath.Join(p.agents, "com.gptadmin.shellmcp.plist")
	_, plistErr := os.Lstat(shellPlist)
	userClientPresent := !errors.Is(plistErr, os.ErrNotExist)
	if legacyRootPresent(ctx, userClientPresent) {
		return false, legacyBlocker(legacyDecision{root: true})
	}
	pending, err := filepath.Glob(filepath.Join(p.archiveRoot, "legacy-client-*", "pending"))
	if err != nil || len(pending) != 0 {
		return false, "unfinished legacy retirement; run restore.sh from its backup before retrying"
	}
	if !userClientPresent {
		return false, ""
	}
	if !legacyOwnedPath(p.etc, true) || !legacyOwnedPath(p.install, true) || !legacyOwnedPath(p.agents, true) || !legacyOwnedPath(shellPlist, false) {
		return false, legacyBlocker(legacyDecision{})
	}

	// Serialize with the legacy CLI (including an auto-update already in flight).
	lock, err := os.Open(p.etc)
	if err != nil {
		return false, "cannot open the legacy installation lock"
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return false, "legacy installation is being modified"
	}
	current, err := os.Lstat(p.etc)
	pinned, statErr := lock.Stat()
	if err != nil || statErr != nil || !os.SameFile(current, pinned) {
		return false, "legacy installation changed during inspection"
	}
	if _, err := os.Lstat(filepath.Join(p.etc, ".bezhands-keep-client")); !errors.Is(err, os.ErrNotExist) {
		return false, "legacy client restored explicitly; automatic retirement is paused"
	}
	settingsPath := filepath.Join(p.etc, "gptadmin.env")
	if !legacyOwnedPath(settingsPath, false) {
		return false, "cannot verify ownership of legacy gptadmin.env"
	}
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		return false, "cannot read legacy gptadmin.env"
	}
	settings, ok := parseLegacySettings(string(raw))
	if !ok {
		return false, "legacy gptadmin.env is not a plain assignment file"
	}
	identity, registry, reason := legacyStorage(p, settings)
	if reason != "" {
		return false, reason
	}
	idle := func() bool { return legacyWorkersIdle(identity) }
	if reason := legacyBlocker(legacyDecision{owned: true, client: settings["HUB_URL"], seed: cfg.NodeSeedURL,
		origin: cfg.PublicOrigin, busy: !idle(), ready: ready()}); reason != "" {
		return false, reason
	}
	jobs, grep, err := inspectLegacyJobs(ctx, p)
	if err != nil {
		return false, err.Error()
	}
	if _, err := os.Lstat(registry); !errors.Is(err, os.ErrNotExist) && !legacyOwnedPath(registry, false) {
		return false, "cannot verify ownership of the legacy MCP registry"
	}
	children, err := shell.LoadLegacyChildren(registry)
	if err != nil {
		return false, "cannot read the legacy MCP registry"
	}
	available := make(map[string]bool)
	for _, pair := range os.Environ() {
		key, value, ok := strings.Cut(pair, "=")
		if ok && value != "" {
			available[key] = true
		}
	}
	err = executor.AdoptLegacyChildren(func(existing []shell.LegacyChild, unavailable map[string]bool) ([]shell.LegacyChild, error) {
		return planLegacyChildren(p, existing, children, available, unavailable)
	}, func() error {
		return archiveLegacyClient(ctx, p, jobs, grep, idle, ready)
	})
	if err != nil {
		return false, err.Error()
	}
	return true, "legacy client archived; restore.sh is in the Full backup directory"
}

func legacyRootPresent(ctx context.Context, userClientPresent bool) bool {
	if _, err := os.Lstat("/Library/LaunchDaemons/com.gptadmin.shellmcp.plist"); !errors.Is(err, os.ErrNotExist) {
		return true
	}
	// Only check for a still-loaded system job without a plist when a user
	// client is a candidate for retirement.
	if !userClientPresent {
		return false
	}
	_, err := legacyLaunchctl(ctx, "print", "system/com.gptadmin.shellmcp")
	return err == nil
}

func legacyOwnedPath(path string, directory bool) bool {
	info, err := os.Lstat(path)
	if err != nil || !(directory && info.IsDir() || !directory && info.Mode().IsRegular()) {
		return false
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || real != filepath.Clean(path) {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid()
}

func legacyWorkersIdle(identity string) bool {
	for _, name := range []string{"shellmcp-workers", "shellmcp-sequence-workers"} {
		path := filepath.Join(identity, name)
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if !legacyOwnedPath(path, true) {
			return false
		}
		dir, err := os.Open(path)
		if err != nil {
			return false
		}
		idle := legacyWorkerDirectoryIdle(dir)
		dir.Close()
		if !idle {
			return false
		}
	}
	return true
}

func legacyWorkerDirectoryIdle(dir *os.File) bool {
	for {
		names, err := dir.Readdirnames(64)
		for _, name := range names {
			if workerstorage.IsOperationEntry(name) {
				return false
			}
		}
		if err != nil {
			return errors.Is(err, io.EOF)
		}
	}
}

func legacyLaunchctl(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "/bin/launchctl", args...).CombinedOutput()
}

type legacyJob struct {
	plist, target string
}

func macLegacyDomains() []string {
	return []string{fmt.Sprintf("gui/%d", os.Geteuid()), fmt.Sprintf("user/%d", os.Geteuid())}
}

func inspectLegacyJobs(ctx context.Context, p legacyPaths) ([]legacyJob, []string, error) {
	domains := macLegacyDomains()
	domainAvailable := false
	for _, domain := range domains {
		if _, err := legacyLaunchctl(ctx, "print", domain); err == nil {
			domainAvailable = true
			break
		}
	}
	if !domainAvailable {
		return nil, nil, errors.New("cannot inspect this user's launchd domain")
	}
	var jobs []legacyJob
	for _, label := range legacyLabels {
		plist := filepath.Join(p.agents, label+".plist")
		present := legacyOwnedPath(plist, false)
		if _, err := os.Lstat(plist); !present && !errors.Is(err, os.ErrNotExist) {
			return nil, nil, fmt.Errorf("cannot verify ownership of %s", label)
		}
		if present {
			wrapper := filepath.Join(p.install, "bin", "run_"+strings.ReplaceAll(strings.TrimPrefix(label, "com.gptadmin."), "-", "_")+".sh")
			if !legacyPlistUses(ctx, plist, label, wrapper) {
				return nil, nil, fmt.Errorf("cannot verify the legacy installation path for %s", label)
			}
		}
		var target string
		for _, domain := range domains {
			check := domain + "/" + label
			out, err := legacyLaunchctl(ctx, "print", check)
			if err != nil {
				continue
			}
			if !present || !launchdMatchesPlist(string(out), plist) {
				return nil, nil, fmt.Errorf("cannot verify the loaded %s", label)
			}
			target = check
			break // gui and user may expose the same registered job.
		}
		if present {
			jobs = append(jobs, legacyJob{plist, target})
		}
	}
	// A separate GrepMesh launch agent deliberately remains enrolled with its
	// own identity. Keep its three stock installer paths, even when unloaded.
	var grep []string
	grepPlist := filepath.Join(p.agents, "com.gptadmin.grepmesh.plist")
	if _, err := os.Lstat(grepPlist); !errors.Is(err, os.ErrNotExist) {
		if !legacyPlistUses(ctx, grepPlist, "com.gptadmin.grepmesh", filepath.Join(p.install, "bin", "run_grepmesh.sh")) {
			return nil, nil, errors.New("cannot verify the legacy GrepMesh paths")
		}
		for _, path := range []string{filepath.Join(p.install, "bin", "run_grepmesh.sh"), filepath.Join(p.install, "bin", "grepmesh-mcp"), filepath.Join(p.etc, "grepmesh.json")} {
			if !legacyOwnedPath(path, false) {
				return nil, nil, errors.New("cannot preserve the legacy GrepMesh paths")
			}
			grep = append(grep, path)
		}
	}
	if err := inspectOtherLegacyJobs(ctx, p, jobs, grepPlist); err != nil {
		return nil, nil, err
	}
	return jobs, grep, nil
}

type launchAgentDefinition struct {
	Label                string
	Program              string
	ProgramArguments     []string
	WorkingDirectory     string
	EnvironmentVariables map[string]string
}

// The declared dependencies matter even if a service is currently unloaded.
// Do not stop or relocate unknown launch agents: their next start must work.
func inspectOtherLegacyJobs(ctx context.Context, p legacyPaths, jobs []legacyJob, grepPlist string) error {
	entries, err := os.ReadDir(p.agents)
	if err != nil {
		return errors.New("cannot inspect this user's LaunchAgents")
	}
	handled := map[string]bool{grepPlist: true}
	for _, job := range jobs {
		handled[job.plist] = true
	}
	for _, entry := range entries {
		path := filepath.Join(p.agents, entry.Name())
		if handled[path] || !strings.EqualFold(filepath.Ext(path), ".plist") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("cannot inspect launch agent %q", entry.Name())
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return fmt.Errorf("cannot verify ownership of launch agent %q", entry.Name())
		}
		if int(st.Uid) != os.Geteuid() {
			continue
		}
		if !legacyOwnedLaunchAgent(path) {
			return fmt.Errorf("cannot verify launch agent %q", entry.Name())
		}
		// plutil accepts both XML and binary plists. Read only the fields the
		// dependency check uses, so unrelated data/date values do not fail it.
		// Neither plutil output nor parser errors (which could contain
		// credentials) belong in the log.
		agent, err := readLaunchAgentDefinition(ctx, path)
		if err != nil || agent.Label == "" {
			return fmt.Errorf("cannot inspect launch agent %q", entry.Name())
		}
		if referencesLegacyPaths(p, agent.Program, agent.WorkingDirectory, agent.ProgramArguments, agent.EnvironmentVariables) {
			return fmt.Errorf("launch agent %q still depends on legacy installation paths", agent.Label)
		}
	}
	return nil
}

// Other launch agents may be symlinks to another user-owned plist. Keep the
// stricter legacyOwnedPath for the client's own files, but allow that here.
func legacyOwnedLaunchAgent(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || !(info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0) {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != os.Geteuid() {
		return false
	}
	target, err := os.Stat(path)
	if err != nil || !target.Mode().IsRegular() {
		return false
	}
	st, ok = target.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid()
}

func readLaunchAgentDefinition(ctx context.Context, path string) (launchAgentDefinition, error) {
	parseCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	extract := func(key, format string) ([]byte, bool, error) {
		raw, err := exec.CommandContext(parseCtx, "/usr/bin/plutil", "-extract", key, format, "-o", "-", path).Output()
		if err != nil {
			if parseCtx.Err() != nil {
				return nil, false, err
			}
			return nil, false, nil
		}
		return raw, true, nil
	}
	text := func(key string) (string, bool, error) {
		raw, present, err := extract(key, "raw")
		return strings.TrimSuffix(string(raw), "\n"), present, err
	}
	var agent launchAgentDefinition
	var err error
	var present bool
	if agent.Label, present, err = text("Label"); err != nil || !present || agent.Label == "" {
		return launchAgentDefinition{}, errors.New("cannot read launch agent")
	}
	if agent.Program, _, err = text("Program"); err != nil {
		return launchAgentDefinition{}, err
	}
	if agent.WorkingDirectory, _, err = text("WorkingDirectory"); err != nil {
		return launchAgentDefinition{}, err
	}
	for _, field := range []struct {
		key string
		out any
	}{
		{"ProgramArguments", &agent.ProgramArguments},
		{"EnvironmentVariables", &agent.EnvironmentVariables},
	} {
		raw, present, err := extract(field.key, "json")
		if err != nil {
			return launchAgentDefinition{}, err
		}
		if present {
			if err := json.Unmarshal(raw, field.out); err != nil {
				return launchAgentDefinition{}, err
			}
		}
	}
	return agent, nil
}

func legacyPlistUses(ctx context.Context, plist, label, wrapper string) bool {
	if !legacyOwnedPath(plist, false) || !legacyOwnedPath(wrapper, false) {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	field := func(key string) string {
		out, err := exec.CommandContext(ctx, "/usr/bin/plutil", "-extract", key, "raw", "-o", "-", plist).Output()
		if err != nil {
			return ""
		}
		return strings.TrimSuffix(string(out), "\n")
	}
	if field("Label") != label {
		return false
	}
	program := field("ProgramArguments.0")
	return program == wrapper || program == "/bin/sh" && field("ProgramArguments.1") == wrapper
}
