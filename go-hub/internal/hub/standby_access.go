package hub

import (
	"encoding/base64"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// While home is lost the owner cannot see who signed in through the standby,
// yet only those credentials need replacing afterwards. The standby keeps the
// first and last sign-in of each connection and hands them to the leader with
// its next pull. The leader writes them to the owner's security journal and
// confirms; only then does the standby forget them.

const (
	standbyAccessParam   = "standby_access"
	standbyAccessFile    = "standby-access.json"
	standbyAccessBatch   = 64
	standbyAccessIDLimit = 128
	standbyAccessSaveGap = time.Minute
)

type standbySignIn struct {
	First int64 `json:"first"`
	Last  int64 `json:"last"`
}

type standbyAccess struct {
	mu      sync.Mutex
	loaded  bool
	saved   time.Time
	entries map[string]standbySignIn
}

func (s *Server) standbyAccessPath() string {
	if s.cfg.ConfigDir == "" {
		return ""
	}
	return filepath.Join(s.cfg.ConfigDir, standbyAccessFile)
}

func readStandbySignIns(path string) map[string]standbySignIn {
	entries := map[string]standbySignIn{}
	if raw, err := os.ReadFile(path); err == nil && json.Unmarshal(raw, &entries) == nil && entries != nil {
		return entries
	}
	return map[string]standbySignIn{}
}

func (s *Server) standbyAccessLocked() *standbyAccess {
	a := &s.standbyAccess
	if !a.loaded {
		a.entries, a.loaded = readStandbySignIns(s.standbyAccessPath()), true
	}
	return a
}

func (s *Server) saveStandbyAccessLocked(a *standbyAccess, now time.Time) {
	path := s.standbyAccessPath()
	raw, err := json.Marshal(a.entries)
	if path == "" || err != nil {
		return
	}
	if err := writeFileAtomic(path, raw, 0o600); err != nil {
		s.connectionRights.report(err)
		return
	}
	a.saved = now
}

// noteStandbySignIn saves a new connection at once and later sign-ins at most
// once a minute: the time of the first sign-in is what the owner needs.
func (s *Server) noteStandbySignIn(id string, now time.Time) {
	a := &s.standbyAccess
	a.mu.Lock()
	defer a.mu.Unlock()
	s.standbyAccessLocked()
	entry, seen := a.entries[id]
	at := now.Unix()
	if !seen {
		entry.First = at
	}
	entry.Last = max(entry.Last, at)
	a.entries[id] = entry
	if !seen || now.Sub(a.saved) >= standbyAccessSaveGap {
		s.saveStandbyAccessLocked(a, now)
	}
}

// standbySignIns are the sign-ins the leader has not confirmed yet.
func (s *Server) standbySignIns() map[string]standbySignIn {
	a := &s.standbyAccess
	a.mu.Lock()
	defer a.mu.Unlock()
	return maps.Clone(s.standbyAccessLocked().entries)
}

// standbyAccessReport is one bounded batch for the query of the next pull.
func standbyAccessReport(entries map[string]standbySignIn) (string, map[string]standbySignIn) {
	if len(entries) == 0 {
		return "", nil
	}
	ids := slices.Sorted(maps.Keys(entries))
	batch := map[string]standbySignIn{}
	for _, id := range ids[:min(len(ids), standbyAccessBatch)] {
		batch[id] = entries[id]
	}
	raw, _ := json.Marshal(batch)
	return base64.RawURLEncoding.EncodeToString(raw), batch
}

// forgetStandbySignIns drops what the leader confirmed, unless the same
// connection signed in again since the report.
func (s *Server) forgetStandbySignIns(reported map[string]standbySignIn) {
	if len(reported) == 0 {
		return
	}
	a := &s.standbyAccess
	a.mu.Lock()
	defer a.mu.Unlock()
	s.standbyAccessLocked()
	for id, sent := range reported {
		if current, ok := a.entries[id]; ok && current.Last <= sent.Last {
			delete(a.entries, id)
		}
	}
	s.saveStandbyAccessLocked(a, s.now())
}

// decodeStandbyAccess reads a report of a standby. Anything malformed is
// refused as a whole, so the standby keeps it and the owner loses nothing.
func decodeStandbyAccess(text string) (map[string]standbySignIn, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(text)
	entries := map[string]standbySignIn{}
	if err != nil || json.Unmarshal(raw, &entries) != nil || len(entries) > standbyAccessBatch {
		return nil, false
	}
	for id, entry := range entries {
		if id == "" || len(id) > standbyAccessIDLimit || entry.First <= 0 || entry.Last < entry.First {
			return nil, false
		}
	}
	return entries, true
}

// recordStandbyAccess writes the sign-ins reported by the standby named
// standby to the owner's security journal.
func (s *Server) recordStandbyAccess(standby, text string) bool {
	entries, ok := decodeStandbyAccess(text)
	if !ok {
		return false
	}
	s.mu.Lock()
	names := map[string]string{}
	for id := range entries {
		names[id] = s.managedMCP[id].ClientID
		if registration := s.oauthClients[id].RegistrationID; registration != "" {
			names[id] = registration
		}
	}
	s.mu.Unlock()
	for _, id := range slices.Sorted(maps.Keys(entries)) {
		fields := map[string]any{"client_id": id, "standby": standby,
			"first_seen": time.Unix(entries[id].First, 0).UTC().Format(time.RFC3339),
			"last_seen":  time.Unix(entries[id].Last, 0).UTC().Format(time.RFC3339)}
		if names[id] != "" {
			fields["client"] = names[id]
		}
		s.authAudit("standby_access", nil, fields)
	}
	return true
}
