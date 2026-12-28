package hub

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func sharedCatalogTools(note string) []map[string]any {
	var tools []map[string]any
	for i := range 20 {
		tools = append(tools, map[string]any{"name": fmt.Sprintf("tool_%d", i), "description": note + strings.Repeat("x", 500),
			"inputSchema": map[string]any{"type": "object"}})
	}
	return tools
}

// Hundreds of connections see the same few catalogs. The file of 1278 repeats
// each of them per connection; loading and saving it once must leave one copy.
func TestSearchSnapshotKeepsEqualCatalogsOnce(t *testing.T) {
	s, child := childSchemaFixture(t, t.TempDir())
	const connections = 200
	entries := map[string]any{}
	for i := range connections {
		note := "common "
		if i == 0 {
			note = "own "
		}
		entries[fmt.Sprintf("connection-%d\x00%s", i, child.AgentID)] = map[string]any{"versioned": true, "child_id": child.AgentID,
			"parent_id": "shell:fixture", "fingerprint": "f", "loaded_at": time.Now().UTC(), "tools": sharedCatalogTools(note)}
	}
	raw, err := json.Marshal(map[string]any{"version": 1, "entries": entries})
	if err != nil {
		t.Fatal(err)
	}
	path := s.searchSnapshotPath("child")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"file of 1278", "file of this version"} {
		loaded := s.loadSearchSnapshot("child")
		if len(loaded) != connections {
			t.Fatalf("%s: %d entries", step, len(loaded))
		}
		lists := map[uintptr]bool{}
		for key, entry := range loaded {
			note := "common "
			if strings.HasPrefix(key, "connection-0\x00") {
				note = "own "
			}
			if want := sharedCatalogTools(note); !reflect.DeepEqual(entry.tools, want) {
				t.Fatalf("%s: %q got another catalog", step, key)
			}
			lists[reflect.ValueOf(entry.tools).Pointer()] = true
		}
		if len(lists) != 2 {
			t.Fatalf("%s: %d copies in memory, want 2", step, len(lists))
		}
		s.saveSearchSnapshot("child", loaded)
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() > int64(len(raw)/10) {
		t.Fatalf("saved %d bytes of %d, err %v", info.Size(), len(raw), err)
	}
}

// A shared list must neither leak to a connection without access nor change
// when one caller edits its answer.
func TestSharedCatalogStaysPerConnection(t *testing.T) {
	s, child := childSchemaFixture(t, t.TempDir())
	cache := s.childSearchCache()
	first := requestWithAuthClaims(httptest.NewRequest("POST", "/mcp", nil), map[string]any{"sub": "first"})
	second := requestWithAuthClaims(httptest.NewRequest("POST", "/mcp", nil), map[string]any{"sub": "second"})
	third := requestWithAuthClaims(httptest.NewRequest("POST", "/mcp", nil), map[string]any{"sub": "third"})
	for _, r := range []string{childSearchCacheKey(first, child), childSearchCacheKey(second, child)} {
		entry := &childSearchSchemaEntry{childID: child.AgentID, parentID: "shell:fixture", fingerprint: childSearchFingerprint(s, child), loadedAt: time.Now()}
		entry.keepTools(cache.entries, sharedCatalogTools(""))
		cache.entries[r] = entry
	}
	a, b := cache.entries[childSearchCacheKey(first, child)], cache.entries[childSearchCacheKey(second, child)]
	if reflect.ValueOf(a.tools).Pointer() != reflect.ValueOf(b.tools).Pointer() {
		t.Fatal("equal catalogs are stored twice")
	}
	if cache.entries[childSearchCacheKey(third, child)] != nil {
		t.Fatal("a connection that never read the catalog has it")
	}
	answer := childSearchToolDefinitions(s, child.AgentID)
	if len(answer) == 0 {
		t.Fatal("no catalog")
	}
	answer[0]["name"] = "edited"
	if firstString(b.tools[0], "name") != "tool_0" {
		t.Fatal("an answer changed the shared catalog")
	}
	b.keepTools(cache.entries, []map[string]any{{"name": "changed"}})
	if len(a.tools) != 20 {
		t.Fatal("a refresh of one connection changed another")
	}
}
