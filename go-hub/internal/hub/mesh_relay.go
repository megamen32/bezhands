package hub

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"slices"
	"strings"
)

// The relay every node uses first. Public relays stay the way for a node the
// relay does not admit. retiredRelayURL was set by hand before the relay existed.
const (
	ownRelayURL     = "https://relay.bezrabotnyi.com:8443"
	retiredRelayURL = "https://vusa.bezrabotnyi.com:7443"

	ownRelayLine     = `relay_policy = [{ url = "` + ownRelayURL + `" }]`
	retiredRelayLine = `relay_policy = [{ url = "` + retiredRelayURL + `" }]`
)

// withRelayPolicy puts the own relay first in meshd.toml while it runs on public
// relays alone or names the retired relay. A relay of the operator's own is kept,
// as is a node with public relays off: that node follows its signed roster.
func withRelayPolicy(config []byte) ([]byte, bool) {
	compact := func(s string) string { return strings.Join(strings.Fields(s), "") }
	lines := strings.SplitAfter(string(config), "\n")
	end := len(lines) // the lines before the first table
	if lines[end-1] == "" {
		end--
	}
	policy, public := -1, false
	for i, line := range lines[:end] {
		if strings.HasPrefix(strings.TrimSpace(line), "[") {
			end = i
			break
		}
		switch trimmed := compact(line); {
		case strings.HasPrefix(trimmed, "relay_policy"):
			policy = i
		case trimmed == "use_n0_public_relays=true":
			public = true
		}
	}
	if policy >= 0 {
		if compact(lines[policy]) != compact(retiredRelayLine) {
			return config, false
		}
		lines[policy] = ownRelayLine + "\n"
		return []byte(strings.Join(lines, "")), true
	}
	if !public {
		return config, false
	}
	if end > 0 && !strings.HasSuffix(lines[end-1], "\n") {
		lines[end-1] += "\n"
	}
	return []byte(strings.Join(slices.Insert(lines, end, ownRelayLine+"\n"), "")), true
}

// withRelayPolicyJSON is withRelayPolicy for mesh-node.json.
func withRelayPolicyJSON(config []byte) ([]byte, bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(config, &fields) != nil || fields == nil {
		return config, false
	}
	var current []struct {
		URL string `json:"url"`
	}
	if raw, ok := fields["relay_policy"]; ok && (string(raw) == "null" || json.Unmarshal(raw, &current) != nil) {
		return config, false
	}
	retired := len(current) == 1 && current[0].URL == retiredRelayURL
	if !retired && !(len(current) == 0 && string(fields["use_n0_public_relays"]) == "true") {
		return config, false
	}
	fields["relay_policy"] = json.RawMessage(`[{"url":"` + ownRelayURL + `"}]`)
	updated, err := json.Marshal(fields)
	return updated, err == nil
}

// useOwnRelay brings the daemon configs a node wrote before the own relay
// existed up to date. A missing file is left to the code that creates it.
func useOwnRelay(cfg orderedConfig) error {
	for _, file := range []struct {
		path  string
		patch func([]byte) ([]byte, bool)
	}{
		{cfg.ObserverConfig, withRelayPolicy},
		{cfg.NodeConfig, withRelayPolicyJSON},
	} {
		if file.path == "" {
			continue
		}
		current, err := os.ReadFile(file.path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if updated, changed := file.patch(current); changed {
			if err := writeSecretFileAtomic(file.path, updated); err != nil {
				return err
			}
			log.Printf("mesh daemon config %s now uses the own relay first", file.path)
		}
	}
	return nil
}
