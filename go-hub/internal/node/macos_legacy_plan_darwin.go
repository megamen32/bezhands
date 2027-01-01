//go:build darwin

package node

import (
	"fmt"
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

func planLegacyChildren(p legacyPaths, existing, source []shell.LegacyChild) ([]shell.LegacyChild, error) {
	known := make(map[string]shell.LegacyChild, len(existing)+len(source))
	for _, agent := range existing {
		known[agent.Ref] = agent
	}
	var additions []shell.LegacyChild
	for _, child := range source {
		if prior, ok := known[child.Ref]; ok {
			same := prior.URL != "" && prior.URL == child.URL ||
				prior.URL == "" && child.URL == "" && prior.Command == child.Command && slices.Equal(prior.Args, child.Args)
			if !same {
				return nil, fmt.Errorf("MCP %q already has a different address or command in full", child.Ref)
			}
			// A definition with a bound credential can only be skipped if
			// the full already has its own matching credential type.
			if (child.EnvCredential != "" && prior.EnvCredential == "") ||
				(child.HeaderCredential != "" && prior.HeaderCredential == "") ||
				(child.OAuth != nil && prior.OAuth == nil) {
				return nil, fmt.Errorf("MCP %q needs its credential configured in full", child.Ref)
			}
			continue
		}
		if child.EnvCredential != "" || child.HeaderCredential != "" || child.OAuth != nil || child.AdminAttached || child.OwnerProfileID != "" {
			return nil, fmt.Errorf("MCP %q needs its credential or owner attachment configured in full", child.Ref)
		}
		values := append([]string{child.Command, child.Cwd}, child.Args...)
		for _, value := range child.Env {
			values = append(values, value)
		}
		for _, value := range values {
			if strings.Contains(value, p.etc) || strings.Contains(value, p.install) {
				return nil, fmt.Errorf("MCP %q still depends on legacy installation paths", child.Ref)
			}
		}
		additions = append(additions, child)
		known[child.Ref] = child
	}
	return additions, nil
}
