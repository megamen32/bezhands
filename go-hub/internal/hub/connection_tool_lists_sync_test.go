package hub

import (
	"context"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/megamen32/gptadmin/go-hub/internal/hub/quorum"
)

// toolListNode is a complete Hub whose record exchange a test drives by hand.
func toolListNode(t *testing.T, id string) exchangeNode {
	t.Helper()
	s, cfg := connectionToolListHub(t)
	return exchangeNode{s, shareToolListNode(t, s, cfg, id)}
}

func shareToolListNode(t *testing.T, s *Server, cfg Config, id string) *quorum.OrderedLwwStore {
	t.Helper()
	store, err := quorum.OpenOrderedLwwStore(filepath.Join(cfg.ConfigDir, "ordered-control.json"), id)
	if err != nil {
		t.Fatal(err)
	}
	s.ordered = &orderedControl{OrderedLwwStore: store, id: id}
	return store
}

func (n exchangeNode) pullFrom(t *testing.T, peer exchangeNode) {
	t.Helper()
	if err := n.pullOrderedRecords(context.Background(), peer.ordered.id, peer.link(n.ordered.id, &exchangeTraffic{}, false)); err != nil {
		t.Fatal(err)
	}
}

func (n exchangeNode) offered(t *testing.T, connection string) []string {
	t.Helper()
	return listedToolNames(connectionToolListRPC(t, n.Server, connection, "tools/list", map[string]any{}))
}

// Any Hub may answer tools/list, for example while the coordinator restarts.
// Without a shared list the client then sees the full catalog.
func TestConnectionToolListReachesEveryNode(t *testing.T) {
	writer, reader := toolListNode(t, "node-a"), toolListNode(t, "node-b")
	full := reader.offered(t, shortListConnection)
	set := func(lists map[string]any) {
		t.Helper()
		if result, status := setConnectionToolLists(t, writer.Server, lists); status != http.StatusOK {
			t.Fatalf("settings_set status=%d %v", status, result)
		}
		reader.pullFrom(t, writer)
	}

	set(map[string]any{shortListConnection: []any{"discover", "schema", "exec", "job"}})
	if got := reader.offered(t, shortListConnection); !reflect.DeepEqual(got, shortToolList) {
		t.Fatalf("the other node offers %v, want %v", got, shortToolList)
	}
	if got := reader.offered(t, fullListConnection); !reflect.DeepEqual(got, full) {
		t.Fatalf("an unlisted connection changed on the other node: %v", got)
	}

	// The other node shows the value, keeps it across a restart and refuses a
	// write that has not seen it.
	settings, _ := reader.callHubTool("settings_get", nil)
	stored := mapValue(mapValue(settings["settings"])["connection_tool_lists"])
	if got := stringSlice(stored[shortListConnection]); !reflect.DeepEqual(got, shortToolList) {
		t.Fatalf("settings_get on the other node = %v", got)
	}
	restarted := New(reader.cfg)
	defer restarted.Close()
	if got := listedToolNames(connectionToolListRPC(t, restarted, shortListConnection, "tools/list", map[string]any{})); !reflect.DeepEqual(got, shortToolList) {
		t.Fatalf("the other node lost the list after a restart: %v", got)
	}

	set(map[string]any{})
	if got := reader.offered(t, shortListConnection); !reflect.DeepEqual(got, full) {
		t.Fatalf("switching off did not reach the other node: %v", got)
	}

	set(map[string]any{shortListConnection: []any{"exec"}})
	history, _ := writer.callHubTool("settings_history", nil)
	off := history["revision"].(int64) - 1
	if result, status := writer.callHubTool("settings_rollback", map[string]any{"revision": off}); status != http.StatusOK {
		t.Fatalf("rollback status=%d %v", status, result)
	}
	reader.pullFrom(t, writer)
	if got := reader.offered(t, shortListConnection); !reflect.DeepEqual(got, full) {
		t.Fatalf("a rollback did not reach the other node: %v", got)
	}
}

// A list chosen before the update is known to one node only.
func TestConnectionToolListChosenBeforeTheUpdateIsShared(t *testing.T) {
	s, cfg := connectionToolListHub(t)
	if result, status := setConnectionToolLists(t, s, map[string]any{shortListConnection: []any{"exec", "job"}}); status != http.StatusOK {
		t.Fatalf("settings_set status=%d %v", status, result)
	}
	updated := exchangeNode{Server: s}
	updated.store = shareToolListNode(t, s, cfg, "node-a")
	if err := s.seedOrderedFromLocal(); err != nil {
		t.Fatal(err)
	}
	reader := toolListNode(t, "node-b")
	reader.pullFrom(t, updated)
	if got := reader.offered(t, shortListConnection); !reflect.DeepEqual(got, []string{"exec", "job"}) {
		t.Fatalf("the other node offers %v", got)
	}
}

// A node that was down when the list was switched off learns it on return and
// does not bring the list back.
func TestConnectionToolListSwitchedOffWhileANodeWasDown(t *testing.T) {
	writer, reader := toolListNode(t, "node-a"), toolListNode(t, "node-b")
	if _, status := setConnectionToolLists(t, writer.Server, map[string]any{shortListConnection: []any{"exec"}}); status != http.StatusOK {
		t.Fatalf("settings_set status=%d", status)
	}
	reader.pullFrom(t, writer)
	if _, status := setConnectionToolLists(t, writer.Server, map[string]any{}); status != http.StatusOK {
		t.Fatalf("settings_set status=%d", status)
	}
	if err := reader.seedOrderedFromLocal(); err != nil { // the start after the pause
		t.Fatal(err)
	}
	writer.pullFrom(t, reader)
	reader.pullFrom(t, writer)
	for _, node := range []exchangeNode{writer, reader} {
		if got := node.offered(t, shortListConnection); !slices.Contains(got, "search") {
			t.Fatalf("%s offers the list that was switched off: %v", node.ordered.id, got)
		}
	}
}

// Without a majority the coordinator cannot promise the change to the others,
// so it changes nothing, not even its own answer.
func TestConnectionToolListIsRefusedWithoutAMajority(t *testing.T) {
	node := toolListNode(t, "node-a")
	node.ordered.configured = true
	full := node.offered(t, shortListConnection)
	before, _ := node.callHubTool("settings_get", nil)
	result, status := setConnectionToolLists(t, node.Server, map[string]any{shortListConnection: []any{"exec"}})
	if status != http.StatusServiceUnavailable {
		t.Fatalf("status=%d %v", status, result)
	}
	after, _ := node.callHubTool("settings_get", nil)
	if !reflect.DeepEqual(before, after) || !reflect.DeepEqual(node.offered(t, shortListConnection), full) {
		t.Fatalf("a refused change took effect: %v", after)
	}
}

func TestMergeToolLists(t *testing.T) {
	record := func(key, value string) quorum.ControlRecord {
		return quorum.ControlRecord{Key: key, Value: []byte(value), Deleted: value == ""}
	}
	for name, test := range map[string]struct {
		present map[string]any
		records []quorum.ControlRecord
		want    map[string]any
	}{
		"nothing known":         {nil, nil, map[string]any{}},
		"new list":              {nil, []quorum.ControlRecord{record("a", `["exec"]`)}, map[string]any{"a": []any{"exec"}}},
		"shared list wins":      {map[string]any{"a": []any{"ro"}, "b": []any{"exec"}}, []quorum.ControlRecord{record("a", `["exec"]`)}, map[string]any{"a": []any{"exec"}, "b": []any{"exec"}}},
		"deleted":               {map[string]any{"a": []any{"ro"}}, []quorum.ControlRecord{record("a", "")}, map[string]any{}},
		"tool of a newer build": {map[string]any{"a": []any{"ro"}}, []quorum.ControlRecord{record("a", `["exec","later"]`)}, map[string]any{"a": []any{"ro"}}},
		"unreadable list":       {nil, []quorum.ControlRecord{record("a", `["search"]`), record("b", `"exec"`)}, map[string]any{}},
	} {
		if got := mergeToolLists(test.present, test.records); !reflect.DeepEqual(got, test.want) {
			t.Errorf("%s: %v, want %v", name, got, test.want)
		}
	}
}
