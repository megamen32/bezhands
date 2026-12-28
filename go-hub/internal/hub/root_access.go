package hub

import (
	"encoding/json"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"

	"github.com/megamen32/gptadmin/go-hub/internal/hub/controlstore"
)

// Root replaces the sudo password: the owner confirms it with a passkey, most
// often on the phone. What an agent may do is decided elsewhere, by its access
// profile and by its own harness. This file only answers whether the owner
// stands behind a root command, and never looks at the command itself.

type rootMode string

const (
	// rootModeOpen never asks. A machine without a record is open, so a new
	// build changes nothing until the owner chooses another mode.
	rootModeOpen rootMode = "open"
	// rootModeWindow asks once and lets a live grant answer after that.
	rootModeWindow rootMode = "window"
	// rootModeEvery asks for each command and ignores grants.
	rootModeEvery rootMode = "every"
)

const (
	// The Hub does not see a chat end, so a session grant has a limit as well.
	rootSessionTTL = 24 * time.Hour
	rootAllTTL     = 6 * time.Hour
	rootRequestTTL = 24 * time.Hour

	rootGrantSession = "session"
	rootGrantAll     = "all"

	rootMaxDevices  = 32
	rootMaxGrants   = 256
	rootAccessFile  = "root_access.json"
	rootAccessBytes = 1 << 20
	// rootAccessDomain is shared by the Hubs: any of them may become the one
	// that queues commands.
	rootAccessDomain = "root_access"
)

// rootAsker is who wants root. Session is what the client says about its chat.
// It never widens a permission: a grant needs the authenticated connection as
// well, so a foreign label can only lead to a new question.
type rootAsker struct {
	Connection string
	Session    string
	Since      time.Time // when the connection was created, zero if unknown
}

type rootGrant struct {
	ID         string    `json:"id"`
	Scope      string    `json:"scope"`
	Machine    string    `json:"machine"`
	Connection string    `json:"connection,omitempty"`
	Session    string    `json:"session,omitempty"`
	Agent      string    `json:"agent,omitempty"`
	GrantedAt  time.Time `json:"granted_at"`
	ExpiresAt  time.Time `json:"expires_at"`
}

type rootState struct {
	Modes   map[string]rootMode             `json:"modes,omitempty"`
	Grants  map[string]rootGrant            `json:"grants,omitempty"`
	Devices map[string]webpush.Subscription `json:"devices,omitempty"`
}

func emptyRootState() rootState {
	return rootState{Modes: map[string]rootMode{}, Grants: map[string]rootGrant{}, Devices: map[string]webpush.Subscription{}}
}

func (s rootState) clone() rootState {
	return rootState{Modes: maps.Clone(s.Modes), Grants: maps.Clone(s.Grants), Devices: maps.Clone(s.Devices)}
}

// needsRoot reports whether a command leaves the ordinary user of its machine.
// Any other named user counts, not only the word root: 0, #0 and a user who may
// use sudo are the same door.
func needsRoot(tool, requested, ordinary string) bool {
	if tool != "shell_exec" && tool != "mcp_manage" {
		return false
	}
	if requested == "" {
		requested = ordinary
	}
	return requested != ordinary || ordinary == "root"
}

// childServerUser is the user a call to mcp_manage would start a program as,
// or empty when it starts none. A child server without a user of its own runs
// as the client. The registry does not say who runs a server that is switched
// on again, so it counts as the client's too.
func childServerUser(arguments map[string]any, runsAs string) string {
	config := mapValue(arguments["config"])
	switch firstString(arguments, "action") {
	case "enable":
		return firstNonEmpty(runsAs, "root")
	case "upsert":
		if firstString(config, "command") == "" {
			return ""
		}
		return firstNonEmpty(firstString(config, "user"), runsAs, "root")
	}
	return ""
}

var errAmbiguousChildServer = errors.New("names in config must be lowercase, as in the schema: otherwise the machine may start something else than the owner sees")

// childServerConfigIsAmbiguous: the client reads the config with rules of Go,
// where "Command" and "command" are one field. The Hub looks at exact names, so
// a second spelling would hide a program from the question and from the owner.
func childServerConfigIsAmbiguous(arguments map[string]any) bool {
	for name := range mapValue(arguments["config"]) {
		if strings.Trim(name, "abcdefghijklmnopqrstuvwxyz0123456789_") != "" {
			return true
		}
	}
	return false
}

func (g rootGrant) covers(machine string, asker rootAsker, now time.Time) bool {
	if g.Machine != machine || !now.Before(g.ExpiresAt) {
		return false
	}
	switch g.Scope {
	case rootGrantAll:
		// A connection made inside the window was not there when the owner
		// opened it.
		return asker.Connection != "" && asker.Since.Before(g.GrantedAt)
	case rootGrantSession:
		return asker.canHoldSession() && g.Connection == asker.Connection && g.Session == asker.Session
	}
	return false
}

func (a rootAsker) canHoldSession() bool { return a.Connection != "" && a.Session != "" }

func (s rootState) asks(machine string) bool {
	mode := s.Modes[machine]
	return mode != "" && mode != rootModeOpen
}

// allows is the whole rule.
func (s rootState) allows(machine string, asker rootAsker, now time.Time) bool {
	switch s.Modes[machine] {
	case "", rootModeOpen:
		return true
	case rootModeWindow:
		for _, grant := range s.Grants {
			if grant.covers(machine, asker, now) {
				return true
			}
		}
	}
	return false
}

// withoutExpired keeps the record small. An expired grant allows nothing even
// where it is still stored.
func (s rootState) withoutExpired(now time.Time) rootState {
	next := s.clone()
	maps.DeleteFunc(next.Grants, func(_ string, g rootGrant) bool { return !now.Before(g.ExpiresAt) })
	return next
}

func newRootGrant(id, scope, machine, agent string, asker rootAsker, now time.Time) (rootGrant, error) {
	grant := rootGrant{ID: id, Scope: scope, Machine: machine, GrantedAt: now}
	switch scope {
	case rootGrantAll:
		grant.ExpiresAt = now.Add(rootAllTTL)
	case rootGrantSession:
		if !asker.canHoldSession() {
			return rootGrant{}, errors.New("this client does not name its chat")
		}
		grant.ExpiresAt = now.Add(rootSessionTTL)
		grant.Connection, grant.Session, grant.Agent = asker.Connection, asker.Session, agent
	default:
		return rootGrant{}, errors.New("unknown grant")
	}
	return grant, nil
}

func (s rootState) withGrant(grant rootGrant, now time.Time) (rootState, error) {
	next := s.withoutExpired(now)
	if len(next.Grants) >= rootMaxGrants {
		return s, errors.New("too many open permissions")
	}
	next.Grants[grant.ID] = grant
	return next, nil
}

// withMode closes the grants of the machine: they belonged to the old mode.
func (s rootState) withMode(machine string, mode rootMode, now time.Time) (rootState, error) {
	if machine == "" || !slices.Contains([]rootMode{rootModeOpen, rootModeWindow, rootModeEvery}, mode) {
		return s, errors.New("unknown mode")
	}
	next := s.withoutExpired(now)
	maps.DeleteFunc(next.Grants, func(_ string, g rootGrant) bool { return g.Machine == machine })
	if mode == rootModeOpen {
		delete(next.Modes, machine)
	} else {
		next.Modes[machine] = mode
	}
	return next, nil
}

// records is the shared form: one record for each mode, grant and device.
func (s rootState) records() map[string]any {
	out := map[string]any{}
	for machine, mode := range s.Modes {
		out["mode/"+machine] = mode
	}
	for id, grant := range s.Grants {
		out["grant/"+id] = grant
	}
	for id, device := range s.Devices {
		out["device/"+id] = device
	}
	return out
}

// rootStateFromRecords refuses a record it cannot read: guessing a mode could
// open a machine.
func rootStateFromRecords(records []controlstore.ControlRecord) (rootState, error) {
	state := emptyRootState()
	for _, record := range records {
		if record.Deleted {
			continue
		}
		var err error
		switch kind, id := splitRootKey(record.Key); kind {
		case "mode":
			var mode rootMode
			err = json.Unmarshal(record.Value, &mode)
			state.Modes[id] = mode
		case "grant":
			var grant rootGrant
			err = json.Unmarshal(record.Value, &grant)
			state.Grants[id] = grant
		case "device":
			var device webpush.Subscription
			err = json.Unmarshal(record.Value, &device)
			state.Devices[id] = device
		}
		if err != nil {
			return rootState{}, errors.New("root settings cannot be read")
		}
	}
	return state, nil
}

func splitRootKey(key string) (kind, id string) {
	for i := range key {
		if key[i] == '/' {
			return key[:i], key[i+1:]
		}
	}
	return "", key
}

func (s *Server) rootAccessPath() string {
	if s.cfg.ConfigDir == "" {
		return ""
	}
	return filepath.Join(s.cfg.ConfigDir, rootAccessFile)
}

// loadRootState reads the shared records, or the file of a Hub that stands
// alone. Without either the state lives in memory, as in a test server.
func (s *Server) loadRootState() (rootState, error) {
	if s.ordered != nil {
		if s.ordered.OrderedLwwStore == nil {
			return rootState{}, errors.New("root settings are not loaded yet")
		}
		return rootStateFromRecords(s.ordered.Records(rootAccessDomain))
	}
	if s.rootAccessPath() == "" {
		s.root.mu.Lock()
		defer s.root.mu.Unlock()
		if s.root.memory == nil {
			return emptyRootState(), nil
		}
		return s.root.memory.clone(), nil
	}
	state := emptyRootState()
	if err := readAccessStateJSON(s.rootAccessPath(), rootAccessBytes, &state); err != nil {
		return rootState{}, errors.New("root settings cannot be read")
	}
	return state, nil
}

// changeRootState is the only writer.
func (s *Server) changeRootState(change func(rootState) (rootState, error)) error {
	s.root.write.Lock()
	defer s.root.write.Unlock()
	before, err := s.loadRootState()
	if err != nil {
		return err
	}
	after, err := change(before)
	if err != nil {
		return err
	}
	if s.ordered != nil {
		return writeOrderedChanges(s.ordered, rootAccessDomain, before.records(), after.records())
	}
	if path := s.rootAccessPath(); path != "" {
		return writeAccessStateJSON(path, after, rootAccessBytes)
	}
	s.root.mu.Lock()
	defer s.root.mu.Unlock()
	kept := after.clone()
	s.root.memory = &kept
	return nil
}
