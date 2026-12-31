package hub

import (
	"testing"
	"time"
)

// The member that renews the list accepts it at once. Every other member must
// ask again as soon as the renewal is due, or the entry stays closed meanwhile.
func TestNoRosterPollOutlastsTheRenewal(t *testing.T) {
	const day = 86400
	r := verifiedRoster{Serial: 1, Issued: 1000, Expires: 1000 + day, MaxStaleness: day, members: map[string]bool{"a": true}}
	for _, row := range []struct {
		name string
		age  int64
		want time.Duration
	}{
		{"fresh", 0, orderedStatusRefresh},
		{"one full wait before it is due", day/2 - 15, 15 * time.Second},
		{"shortly before it is due", day/2 - 4, 4 * time.Second},
		{"the last second", day/2 - 1, time.Second},
		{"due", day / 2, time.Second},
		{"overdue", day/2 + 600, time.Second},
	} {
		if got := rosterPollInterval(r, "a", r.Issued+row.age); got != row.want {
			t.Errorf("%s: %s, want %s", row.name, got, row.want)
		}
	}
}

func TestNoWriterReason(t *testing.T) {
	local := orderedObservation{Node: "c", Writer: "b", Roster: "r2"}
	for _, row := range []struct {
		want        string
		coordinator orderedObservation
	}{
		{"writer_unanswered", orderedObservation{}},
		{"roster_in_transition", orderedObservation{Node: "b", Writer: "b", Roster: "r3", Writable: true}},
		{"writer_stalled", orderedObservation{Node: "b", Writer: "b", Roster: "r2", Stalled: true}},
		{"writer_not_writable", orderedObservation{Node: "b", Writer: "b", Roster: "r2"}},
		{"peer_unanswered", orderedObservation{Node: "b", Writer: "b", Roster: "r2", Writable: true}},
	} {
		if got := noWriterReason(local, row.coordinator); got != row.want {
			t.Errorf("%+v: %q, want %q", row.coordinator, got, row.want)
		}
	}
}
