package executorcutover

import "testing"

func TestRetiredMode(t *testing.T) {
	for _, tc := range []struct {
		mode string
		want bool
	}{{"ordered", true}, {" Raft ", true}, {"off", false}, {"", false}} {
		if got := retiredMode(tc.mode); got != tc.want {
			t.Errorf("retiredMode(%q) = %v; want %v", tc.mode, got, tc.want)
		}
	}
}

func TestOrderedSnapshot(t *testing.T) {
	for _, tc := range []struct {
		body              string
		retained, invalid bool
	}{
		{`{}`, false, false},
		{`{"writer_id":"local","generation":2}`, false, false},
		{`{"control_source":"old"}`, true, false},
		{`{"taken_over":true}`, true, false},
		{`{"taken_over":"true"}`, false, true},
		{`{`, false, true},
	} {
		got, err := orderedSnapshot([]byte(tc.body))
		if got != tc.retained || (err != nil) != tc.invalid {
			t.Errorf("orderedSnapshot(%s) = %v, %v", tc.body, got, err)
		}
	}
}
