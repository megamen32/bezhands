//go:build darwin

package node

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	shell "github.com/megamen32/gptadmin/go-shellmcp/runtime"
)

func parseLegacySettings(raw string) (map[string]string, bool) {
	var settings = make(map[string]string)
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(strings.TrimPrefix(line, "export "), "=")
		if !ok || key == "" || strings.IndexFunc(key, func(c rune) bool {
			return c != '_' && (c < '0' || c > '9') && (c < 'A' || c > 'Z') && (c < 'a' || c > 'z')
		}) >= 0 {
			return nil, false
		}
		value = strings.TrimSpace(value)
		if n := len(value); n >= 2 && (value[0] == '"' || value[0] == '\'') && value[0] == value[n-1] {
			value = value[1 : n-1]
		}
		settings[strings.TrimSpace(key)] = value
	}
	return settings, true
}

func under(path, root string) bool {
	path = filepath.Clean(path)
	return path == root || strings.HasPrefix(path, root+string(filepath.Separator))
}

func belowLegacyPath(path string, p legacyPaths) bool {
	return under(path, p.etc) || under(path, p.install)
}

func legacyStorage(p legacyPaths, env map[string]string) (identity, registry, reason string) {
	identity = env["SHELL_IDENTITY_DIR"]
	if identity == "" {
		identity = env["SHELLMCP_IDENTITY_DIR"]
	}
	if identity == "" {
		identity = p.etc
	}
	registry = env["SHELLMCP_MCP_CONFIG"]
	if registry == "" {
		registry = env["GPTADMIN_MCP_CONFIG"]
	}
	if registry == "" {
		registry = env["GPTADMIN_MCP_AGENTS_DIR"]
	}
	defaultRegistry := filepath.Join(p.etc, "mcp-supervisor.json")
	if registry == "" {
		registry = defaultRegistry
	}
	if !belowLegacyPath(identity, p) || filepath.Clean(registry) != defaultRegistry {
		reason = "legacy client uses nonstandard identity or MCP registry paths"
	}
	return filepath.Clean(identity), registry, reason
}

func launchdMatchesPlist(out, plist string) bool {
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "path = "+plist {
			return true
		}
	}
	return false
}

// Expansion must use the same syntax as the child runtime, but only the
// presence of a nonempty variable is needed. Never copy or return its value.
func legacyEnvironmentAvailable(child shell.LegacyChild, available map[string]bool) bool {
	complete := true
	check := func(value string) {
		_ = os.Expand(value, func(name string) string {
			complete = complete && available[name]
			return ""
		})
	}
	for _, value := range child.Env {
		check(value)
	}
	if !child.AdminAttached {
		for _, value := range child.Headers {
			check(value)
		}
	}
	return complete
}

// Both definitions must request the same authorization; the executor
// separately establishes whether Full has usable local authorization.
func legacyOAuthMatches(child, prior shell.LegacyChild) bool {
	if child.OAuth == nil {
		return true
	}
	if prior.OAuth == nil || !prior.OAuth.Enabled || !child.OAuth.Enabled {
		return false
	}
	resource := func(agent shell.LegacyChild) string {
		if agent.OAuth.Resource != "" {
			return agent.OAuth.Resource
		}
		return agent.URL
	}
	return resource(child) == resource(prior) && child.OAuth.Scope == prior.OAuth.Scope
}

// Dependencies may be embedded in arguments and environment values (for
// example PATH or --config=...). Keep the same conservative check for child
// definitions and launch agents, rather than recognizing particular services.
func referencesLegacyPaths(p legacyPaths, command, cwd string, args []string, env map[string]string) bool {
	refers := func(value string) bool {
		return (p.etc != "" && strings.Contains(value, p.etc)) ||
			(p.install != "" && strings.Contains(value, p.install))
	}
	if refers(command) || refers(cwd) {
		return true
	}
	for _, value := range args {
		if refers(value) {
			return true
		}
	}
	for _, value := range env {
		if refers(value) {
			return true
		}
	}
	return false
}

func planLegacyChildren(p legacyPaths, existing, source []shell.LegacyChild, available, unavailable map[string]bool) ([]shell.LegacyChild, error) {
	known := make(map[string]shell.LegacyChild, len(existing)+len(source))
	for _, agent := range existing {
		if referencesLegacyPaths(p, agent.Command, agent.Cwd, agent.Args, agent.Env) {
			return nil, fmt.Errorf("MCP %q still depends on legacy installation paths", agent.Ref)
		}
		known[agent.Ref] = agent
	}
	var additions []shell.LegacyChild
	for _, child := range source {
		if !legacyEnvironmentAvailable(child, available) {
			return nil, fmt.Errorf("MCP %q needs an environment variable configured in full", child.Ref)
		}
		if prior, ok := known[child.Ref]; ok {
			same := prior.URL != "" && prior.URL == child.URL ||
				prior.URL == "" && child.URL == "" && prior.Command == child.Command &&
					slices.Equal(prior.Args, child.Args) && prior.Cwd == child.Cwd
			if !same {
				return nil, fmt.Errorf("MCP %q already has a different address or command, or a different working directory in full", child.Ref)
			}
			if child.Enabled && !prior.Enabled {
				return nil, fmt.Errorf("MCP %q is disabled in full", child.Ref)
			}
			if !legacyEnvironmentAvailable(prior, available) {
				return nil, fmt.Errorf("MCP %q needs an environment variable configured in full", child.Ref)
			}
			// A matching command or URL does not establish that its old
			// environment/header bindings are configured in the replacement.
			if (len(child.Env) != 0 && !maps.Equal(child.Env, prior.Env)) ||
				(len(child.Headers) != 0 && !maps.Equal(child.Headers, prior.Headers)) {
				return nil, fmt.Errorf("MCP %q needs its environment or headers configured in full", child.Ref)
			}
			// A definition with a bound credential can only be skipped if
			// full already has its own usable, matching credential type.
			if unavailable[prior.Ref] || (child.EnvCredential != "" && prior.EnvCredential == "") ||
				(child.HeaderCredential != "" && prior.HeaderCredential == "") ||
				!legacyOAuthMatches(child, prior) {
				return nil, fmt.Errorf("MCP %q needs its credential configured in full", child.Ref)
			}
			continue
		}
		if child.EnvCredential != "" || child.HeaderCredential != "" || child.OAuth != nil || child.AdminAttached || child.OwnerProfileID != "" {
			return nil, fmt.Errorf("MCP %q needs its credential or owner attachment configured in full", child.Ref)
		}
		if referencesLegacyPaths(p, child.Command, child.Cwd, child.Args, child.Env) {
			return nil, fmt.Errorf("MCP %q still depends on legacy installation paths", child.Ref)
		}
		additions = append(additions, child)
		known[child.Ref] = child
	}
	return additions, nil
}
