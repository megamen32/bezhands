package hub

import "testing"

func TestLeafEntryServesTheNetworkName(t *testing.T) {
	const own = `{"listen":"192.0.2.1:8443","sites":["other.example"]}`
	for _, c := range []struct{ setting, origin, want string }{
		{"", "https://Hub.example", `{"listen":"0.0.0.0:443","sites":["hub.example"]}`},
		{"", "https://hub.example:443", `{"listen":"0.0.0.0:443","sites":["hub.example"]}`},
		{own, "https://hub.example", own},
		{"", "https://hub.example:8443", ""},
		{"", "http://hub.example", ""},
		{"", "", ""},
	} {
		if got := leafEntry(c.setting, c.origin); got != c.want {
			t.Errorf("leafEntry(%q, %q) = %q", c.setting, c.origin, got)
		}
	}
}
