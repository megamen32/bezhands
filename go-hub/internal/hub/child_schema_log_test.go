package hub

import (
	"testing"
	"time"
)

func TestChildSchemaLogWindowDecision(t *testing.T) {
	now := time.Unix(600, 0)
	for _, tc := range []struct {
		name      string
		end, want time.Time
		seen, log bool
	}{
		{"first failure", time.Time{}, now.Add(time.Minute), false, true},
		{"repeat in window", now.Add(time.Second), now.Add(time.Second), true, false},
		{"different failure in window", now.Add(time.Second), now.Add(time.Second), false, true},
		{"repeat in new window", now, now.Add(time.Minute), true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			end, emit := childSchemaLogDecision(now, tc.end, time.Minute, tc.seen)
			if !end.Equal(tc.want) || emit != tc.log {
				t.Fatalf("end = %v, log = %v; want %v, %v", end, emit, tc.want, tc.log)
			}
		})
	}
}

func TestChildSchemaLogIntervalConfig(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want time.Duration
		ok   bool
	}{
		{"", time.Minute, true},
		{"not-a-duration", time.Minute, false},
		{"0s", time.Minute, false},
		{"999ms", time.Minute, false},
		{"1s", time.Second, true},
		{"1h", time.Hour, true},
		{"61m", time.Minute, false},
	} {
		got, ok := parseChildSchemaLogInterval(tc.raw)
		if got != tc.want || ok != tc.ok {
			t.Errorf("%q: got %v, %v; want %v, %v", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}
