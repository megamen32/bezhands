package hub

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"

	"github.com/megamen32/gptadmin/go-hub/internal/hub/quorum"
)

// connectionToolListsDomain holds one shared record per connection. Any Hub can
// answer tools/list, so all of them need the same lists. Other settings, such
// as storage limits, describe one machine and stay with it.
const connectionToolListsDomain = "connection_tool_list"

// mergeToolLists applies shared records to the lists of this Hub: a deleted
// record removes the list. A list this build cannot read, for example one that
// names a tool of a newer build, is skipped and leaves the present one.
func mergeToolLists(present map[string]any, records []quorum.ControlRecord) map[string]any {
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
	if s.ordered == nil {
		return nil
	}
	shared := mergeToolLists(nil, s.ordered.Records(connectionToolListsDomain))
	if err := writeOrderedChanges(s.ordered, connectionToolListsDomain, shared, s.connectionToolListsLocked()); err != nil {
		return fmt.Errorf("%s was not changed: %w", connectionToolListsSetting, err)
	}
	return nil
}

// applySharedToolListsLocked takes over the lists chosen on another Hub. The
// change gets its own revision, so an older expected_revision is refused.
func (s *Server) applySharedToolListsLocked() error {
	present := s.connectionToolListsLocked()
	merged := mergeToolLists(present, s.ordered.Records(connectionToolListsDomain))
	if len(present) == 0 && len(merged) == 0 || reflect.DeepEqual(present, merged) {
		return nil
	}
	s.settings.Values[connectionToolListsSetting] = merged
	revision := s.recordSettingsRevisionLocked("system", "other_node", map[string]any{
		connectionToolListsSetting: map[string]any{"old": present, "new": merged},
	})
	s.addAuditLocked("hub_settings_changed", map[string]any{"revision": revision.Revision, "actor": revision.Actor, "source": revision.Source, "changed": revision.Changes})
	return s.saveRegistryStateLocked()
}
