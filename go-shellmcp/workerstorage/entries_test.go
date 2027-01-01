package workerstorage

import "testing"

func TestIsOperationEntry(t *testing.T) {
	for name, want := range map[string]bool{
		".capacity.lock": false,
		".retired-0011":  false,
		"active-worker":  true,
	} {
		if got := IsOperationEntry(name); got != want {
			t.Errorf("IsOperationEntry(%q) = %t; want %t", name, got, want)
		}
	}
}
