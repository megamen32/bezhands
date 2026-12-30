package hub

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"time"
)

const searchSnapshotLimit = 32 << 20

// searchSchemaSnapshot keeps each distinct tool list once. Entries name theirs
// by digest.
type searchSchemaSnapshot struct {
	Version int                           `json:"version"`
	Entries map[string]searchSchemaRecord `json:"entries"`
	Lists   map[string][]map[string]any   `json:"lists"`
}
type searchSchemaRecord struct {
	CatalogDigest string    `json:"catalog_digest,omitempty"`
	Versioned     bool      `json:"versioned"`
	ChildID       string    `json:"child_id"`
	ParentID      string    `json:"parent_id"`
	Fingerprint   string    `json:"fingerprint"`
	AttemptedAt   time.Time `json:"attempted_at,omitempty"`
	Error         string    `json:"error,omitempty"`
	LoadedAt      time.Time `json:"loaded_at"`
	List          string    `json:"list,omitempty"`
	// Tools is the inline list of a snapshot written by 1278.
	// REMOVE_AFTER(2027-03-01): read version 2 only.
	Tools []map[string]any `json:"tools,omitempty"`
}

func (s *Server) searchSnapshotPath(kind string) string {
	if s.cfg.ConfigDir == "" {
		return ""
	}
	return filepath.Join(s.cfg.ConfigDir, "search_"+kind+"_catalog.json")
}
func (s *Server) loadSearchSnapshot(kind string) map[string]*childSearchSchemaEntry {
	out := map[string]*childSearchSchemaEntry{}
	path := s.searchSnapshotPath(kind)
	if path == "" {
		return out
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > searchSnapshotLimit {
		return out
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	var snapshot searchSchemaSnapshot
	if json.Unmarshal(data, &snapshot) != nil || (snapshot.Version != 1 && snapshot.Version != 2) {
		return out
	}
	lists := make(map[string][]map[string]any, len(snapshot.Lists))
	for name, list := range snapshot.Lists {
		lists[name] = boundedSearchChildTools(list)
	}
	for key, record := range snapshot.Entries {
		tools, known := lists[record.List]
		if !known && snapshot.Version != 1 || record.ChildID == "" || record.Fingerprint == "" || record.LoadedAt.IsZero() {
			continue
		}
		entry := &childSearchSchemaEntry{catalogDigest: record.CatalogDigest, versioned: record.Versioned, childID: record.ChildID, parentID: record.ParentID, fingerprint: record.Fingerprint, loadedAt: record.LoadedAt, attemptedAt: record.AttemptedAt, err: record.Error}
		if entry.tools, entry.toolsDigest = tools, record.List; snapshot.Version == 1 {
			entry.keepTools(out, boundedSearchChildTools(record.Tools))
		}
		out[key] = entry
	}
	return out
}

// Only opaque principal hashes and bounded schemas are persisted, never
// request headers, claims, cookies or credentials. buildSearchSnapshot copies
// the value records while the cache lock is held; writeSearchSnapshot does the
// marshal, fsync and rename without the lock so a large catalog cannot stall
// schema reads.
func buildSearchSnapshot(entries map[string]*childSearchSchemaEntry) searchSchemaSnapshot {
	snapshot := searchSchemaSnapshot{Version: 2, Entries: map[string]searchSchemaRecord{}, Lists: map[string][]map[string]any{}}
	for key, e := range entries {
		if e.fingerprint == "" || e.loadedAt.IsZero() || len(e.tools) == 0 {
			continue
		}
		snapshot.Entries[key] = searchSchemaRecord{CatalogDigest: e.catalogDigest, Versioned: e.versioned, ChildID: e.childID, ParentID: e.parentID, Fingerprint: e.fingerprint, LoadedAt: e.loadedAt, AttemptedAt: e.attemptedAt, Error: e.err, List: e.toolsDigest}
		snapshot.Lists[e.toolsDigest] = e.tools
	}
	return snapshot
}

func (s *Server) saveSearchSnapshot(kind string, entries map[string]*childSearchSchemaEntry) {
	s.writeSearchSnapshot(kind, buildSearchSnapshot(entries))
}

func (s *Server) writeSearchSnapshot(kind string, snapshot searchSchemaSnapshot) {
	path := s.searchSnapshotPath(kind)
	if path == "" {
		return
	}
	data, err := json.Marshal(snapshot)
	if err != nil || len(data) > searchSnapshotLimit {
		return
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".search-catalog-")
	if err != nil {
		return
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(name, path)
	}
	if err != nil {
		log.Printf("search catalog snapshot write failed: %v", err)
	}
}
