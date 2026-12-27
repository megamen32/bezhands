package hub

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/megamen32/gptadmin/go-hub/internal/hub/controlstore"
)

// toolListNode is a complete Hub whose record exchange a test drives by hand.
func toolListNode(t *testing.T, id string) exchangeNode {
	t.Helper()
	s, cfg := connectionToolListHub(t)
	return exchangeNode{s, shareToolListNode(t, s, cfg, id)}
}

func shareToolListNode(t *testing.T, s *Server, cfg Config, id string) *controlstore.OrderedLwwStore {
	t.Helper()
	store, err := controlstore.OpenOrderedLwwStore(filepath.Join(cfg.ConfigDir, "ordered-control.json"), id)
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
	restarted := New(node.cfg)
	defer restarted.Close()
	if saved, _ := restarted.callHubTool("settings_get", nil); !bytes.Equal(orderedJSON(before), orderedJSON(saved)) {
		t.Fatalf("a refused change is still on disk: %v", saved)
	}
	if !reflect.DeepEqual(before, after) || !reflect.DeepEqual(node.offered(t, shortListConnection), full) {
		t.Fatalf("a refused change took effect: %v", after)
	}
}

// The majority can disappear between the check and the shared write.
func TestConnectionToolListIsTakenBackWhenTheMajorityIsLost(t *testing.T) {
	node := toolListNode(t, "node-a")
	full := node.offered(t, shortListConnection)
	checks := 0
	node.ordered.sequencePromotion = func() error {
		if checks++; checks > 1 {
			return errors.New("majority lost")
		}
		return nil
	}
	if result, status := setConnectionToolLists(t, node.Server, map[string]any{shortListConnection: []any{"exec"}}); status != http.StatusServiceUnavailable {
		t.Fatalf("status=%d %v", status, result)
	}
	restarted := New(node.cfg)
	defer restarted.Close()
	for name, s := range map[string]*Server{"running": node.Server, "restarted": restarted} {
		if got := listedToolNames(connectionToolListRPC(t, s, shortListConnection, "tools/list", map[string]any{})); !reflect.DeepEqual(got, full) {
			t.Fatalf("the %s Hub offers %v", name, got)
		}
	}
	if rows := node.store.Records(connectionToolListsDomain); len(rows) != 0 {
		t.Fatalf("a refused list was shared: %v", rows)
	}
}

// A change that this Hub cannot store must not reach the others either.
func TestConnectionToolListThatCannotBeStoredIsNotShared(t *testing.T) {
	writer, reader := toolListNode(t, "node-a"), toolListNode(t, "node-b")
	full := reader.offered(t, shortListConnection)
	stored := writer.cfg.RegistryStateFile
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	offerFull := func(step string) {
		t.Helper()
		reader.pullFrom(t, writer)
		for _, node := range []exchangeNode{writer, reader} {
			if got := node.offered(t, shortListConnection); !reflect.DeepEqual(got, full) {
				t.Fatalf("%s: %s offers %v", step, node.ordered.id, got)
			}
		}
	}
	writer.cfg.RegistryStateFile = filepath.Join(blocker, "registry_state.json")
	if result, status := setConnectionToolLists(t, writer.Server, map[string]any{shortListConnection: []any{"exec"}}); status != http.StatusInternalServerError {
		t.Fatalf("status=%d %v", status, result)
	}
	offerFull("settings_set")

	writer.cfg.RegistryStateFile = stored
	for _, lists := range []map[string]any{{shortListConnection: []any{"exec"}}, {}} {
		if result, status := setConnectionToolLists(t, writer.Server, lists); status != http.StatusOK {
			t.Fatalf("status=%d %v", status, result)
		}
	}
	history, _ := writer.callHubTool("settings_history", nil)
	writer.cfg.RegistryStateFile = filepath.Join(blocker, "registry_state.json")
	if result, status := writer.callHubTool("settings_rollback", map[string]any{"revision": history["revision"].(int64) - 1}); status != http.StatusInternalServerError {
		t.Fatalf("rollback status=%d %v", status, result)
	}
	offerFull("settings_rollback")
}

// A Node hears executors that the shared records do not name. Learning a list
// must not put them to a vote: only the coordinator may enroll, and before a
// coordinator is known nobody can answer.
func TestConnectionToolListIsLearnedBesideAnUnrecordedExecutor(t *testing.T) {
	for name, status := range map[string]string{
		"follower":           `{"roles":{"coordinator":{"owner_node_id":"node-a"}}}`,
		"no coordinator yet": `{"roles":{}}`,
	} {
		t.Run(name, func(t *testing.T) {
			writer, reader := toolListNode(t, "node-a"), toolListNode(t, "node-b")
			if result, status := setConnectionToolLists(t, writer.Server, map[string]any{shortListConnection: []any{"exec"}}); status != http.StatusOK {
				t.Fatalf("settings_set status=%d %v", status, result)
			}
			executor := func(id string) Agent {
				return Agent{AgentID: "shell:" + id, Name: "Shell: " + id, Kind: "virtual_shell", Transport: "long_poll", Status: "offline", LastSeen: 100,
					Meta: map[string]any{"approved": true, "server_id": "dev-" + id, "fingerprint": "fp-" + id, "public_key": "pk-" + id}}
			}
			rows := enrollmentRows(persistentRegistryState{Agents: map[string]Agent{"shell:enrolled": executor("enrolled")}})
			if err := writeOrderedChanges(writer.ordered, "enrollment", nil, rows); err != nil {
				t.Fatal(err)
			}
			reader.ordered.configured = true
			reader.ordered.statusFile = filepath.Join(t.TempDir(), "status.json")
			if err := os.WriteFile(reader.ordered.statusFile, []byte(status), 0o600); err != nil {
				t.Fatal(err)
			}
			heard := executor("heard")
			reader.mu.Lock()
			reader.agents[heard.AgentID] = &heard
			reader.mu.Unlock()

			reader.pullFrom(t, writer)
			var disk persistentRegistryState
			if err := readAccessStateJSON(reader.registryStatePath(), 16<<20, &disk); err != nil {
				t.Fatal(err)
			}
			if got := stringSlice(mapValue(disk.Settings.Values[connectionToolListsSetting])[shortListConnection]); !reflect.DeepEqual(got, []string{"exec"}) {
				t.Fatalf("list on disk = %v", got)
			}
			if _, applied := disk.Agents["shell:enrolled"]; !applied {
				t.Fatal("the enrollment of the same batch was not applied")
			}
			if _, recorded := disk.Agents[heard.AgentID]; recorded {
				t.Fatal("the Node recorded an executor that the coordinator has not enrolled")
			}
			if n := len(reader.store.Records("enrollment")); n != 1 {
				t.Fatalf("the Node ordered an enrollment: %d records", n)
			}
		})
	}
}

func TestMergeToolLists(t *testing.T) {
	record := func(key, value string) controlstore.ControlRecord {
		return controlstore.ControlRecord{Key: key, Value: []byte(value), Deleted: value == ""}
	}
	for name, test := range map[string]struct {
		present map[string]any
		records []controlstore.ControlRecord
		want    map[string]any
	}{
		"nothing known":         {nil, nil, map[string]any{}},
		"new list":              {nil, []controlstore.ControlRecord{record("a", `["exec"]`)}, map[string]any{"a": []any{"exec"}}},
		"shared list wins":      {map[string]any{"a": []any{"ro"}, "b": []any{"exec"}}, []controlstore.ControlRecord{record("a", `["exec"]`)}, map[string]any{"a": []any{"exec"}, "b": []any{"exec"}}},
		"deleted":               {map[string]any{"a": []any{"ro"}}, []controlstore.ControlRecord{record("a", "")}, map[string]any{}},
		"tool of a newer build": {map[string]any{"a": []any{"ro"}}, []controlstore.ControlRecord{record("a", `["exec","later"]`)}, map[string]any{"a": []any{"ro"}}},
		"unreadable list":       {nil, []controlstore.ControlRecord{record("a", `["search"]`), record("b", `"exec"`)}, map[string]any{}},
	} {
		if got := mergeToolLists(test.present, test.records); !reflect.DeepEqual(got, test.want) {
			t.Errorf("%s: %v, want %v", name, got, test.want)
		}
	}
}
