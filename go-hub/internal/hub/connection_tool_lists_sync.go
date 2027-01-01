package hub

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"reflect"

	"github.com/megamen32/gptadmin/go-hub/internal/hub/controlstore"
)

// connectionToolListsDomain holds one shared record per connection. Any Hub can
// answer tools/list, so all of them need the same lists. Other settings, such
// as storage limits, describe one machine and stay with it.
const connectionToolListsDomain = "connection_tool_list"

// mergeToolLists applies shared records to the lists of this Hub: a deleted
// record removes the list. A list this build cannot read, for example one that
// names a tool of a newer build, is skipped and leaves the present one.
func mergeToolLists(present map[string]any, records []controlstore.ControlRecord) map[string]any {
	merged := maps.Clone(present)
	if merged == nil {
		merged = map[string]any{}
	}
	for _, record := range records {
		if record.Deleted {
			delete(merged, record.Key)
			continue
		}
		var names any
		if json.Unmarshal(record.Value, &names) != nil {
			continue
		}
		clean, err := validateConnectionToolLists(map[string]any{record.Key: names})
		if err != nil {
			continue
		}
		maps.Copy(merged, clean.(map[string]any))
	}
	return merged
}

func (s *Server) connectionToolListsLocked() map[string]any {
	return mapValue(s.settings.Values[connectionToolListsSetting])
}

// shareToolListsLocked records the difference between the shared lists and the
// chosen ones. The other Hubs learn it through the record exchange.
func (s *Server) shareToolListsLocked() error {
	shared := mergeToolLists(nil, s.ordered.Records(connectionToolListsDomain))
	return writeOrderedChanges(s.ordered, connectionToolListsDomain, shared, s.connectionToolListsLocked())
}

// storeSettingsLocked keeps a settings change on disk and passes changed tool
// lists to the other Hubs. The local write comes before the shared one: it can
// be taken back, while the others act on a shared record at once.
// The rest of the settings belong to this Hub alone, so a follower saves them
// too: executor changes it only heard about must not make that write fail.
func (s *Server) storeSettingsLocked(previous map[string]any, undo func()) (error, int) {
	old, chosen := previous[connectionToolListsSetting], s.settings.Values[connectionToolListsSetting]
	share := s.ordered != nil && fmt.Sprint(old) != fmt.Sprint(chosen)
	if share {
		if err := s.ordered.writable(); err != nil {
			undo()
			return notShared(err), http.StatusServiceUnavailable
		}
	}
	if err := s.saveObservedRegistryLocked(); err != nil {
		undo()
		return errors.New("failed to persist settings"), http.StatusInternalServerError
	}
	if !share {
		return nil, http.StatusOK
	}
	err := s.shareToolListsLocked()
	if err == nil {
		return nil, http.StatusOK
	}
	// The majority was lost in between. The file keeps the newest revision, so
	// the way back is one more revision with the previous values.
	s.settings.Values = previous
	s.recordSettingsRevisionLocked("system", "not_shared", map[string]any{connectionToolListsSetting: map[string]any{"old": chosen, "new": old}})
	if saveErr := s.saveObservedRegistryLocked(); saveErr != nil {
		log.Printf("registry state save failed: %v", saveErr)
	}
	return notShared(err), http.StatusServiceUnavailable
}

func notShared(err error) error {
	return fmt.Errorf("%s was not changed: %w", connectionToolListsSetting, err)
}

// applySharedToolListsLocked takes over the lists chosen on another Hub. The
// change gets its own revision, so an older expected_revision is refused. The
// shared records are durable by themselves, and every start applies them again,
// so a failed copy to the registry file stops neither the start nor the records
// that arrived together with a list.
func (s *Server) applySharedToolListsLocked() {
	present := s.connectionToolListsLocked()
	merged := mergeToolLists(present, s.ordered.Records(connectionToolListsDomain))
	if len(present) == 0 && len(merged) == 0 || reflect.DeepEqual(present, merged) {
		return
	}
	s.settings.Values[connectionToolListsSetting] = merged
	revision := s.recordSettingsRevisionLocked("system", "other_node", map[string]any{
		connectionToolListsSetting: map[string]any{"old": present, "new": merged},
	})
	s.addAuditLocked("hub_settings_changed", map[string]any{"revision": revision.Revision, "actor": revision.Actor, "source": revision.Source, "changed": revision.Changes})
	if err := s.saveSettingsOnlyLocked(); err != nil {
		log.Printf("settings from another Hub were not saved: %v", err)
	}
}

// saveSettingsOnlyLocked leaves the executors in the registry file as they are.
// The ordinary save also orders changed enrollments, which only a coordinator
// with a majority may do.
func (s *Server) saveSettingsOnlyLocked() error {
	path := s.registryStatePath()
	if path == "" {
		return nil
	}
	return withStateFileLock(path, func() error {
		var disk persistentRegistryState
		if err := readAccessStateJSON(path, 16<<20, &disk); err != nil {
			return err
		}
		disk.Settings, disk.SettingsRevision, disk.SettingsHistory = s.settings, s.settingsRevision, s.settingsHistory
		return writeAccessStateJSON(path, disk, 16<<20)
	})
}
