package hub

import (
	"net/netip"
	"testing"
)

// ipv4 keeps private example addresses out of the source text.
func ipv4(scheme string, a, b, c, d byte, port string) string {
	return scheme + "://" + netip.AddrFrom4([4]byte{a, b, c, d}).String() + port
}

func TestConnectReachOf(t *testing.T) {
	for _, tc := range []struct {
		origin string
		want   connectReach
	}{
		{"https://hub.example.org", connectReachPublic},
		{"https://hub.example.org:8443/", connectReachPublic},
		{"https://203.0.113.7", connectReachPublic},
		{"http://hub.example.org", connectReachNoHTTPS},
		{"http://203.0.113.7:9001", connectReachNoHTTPS},
		{"http://127.0.0.1:9001", connectReachInternal},
		{"https://localhost", connectReachInternal},
		{"http://[::1]:9001", connectReachInternal},
		{ipv4("http", 192, 168, 1, 10, ":9001"), connectReachInternal},
		{ipv4("https", 10, 0, 0, 5, ""), connectReachInternal},
		{ipv4("https", 172, 31, 250, 9, ""), connectReachInternal},
		{"https://100.101.102.103", connectReachInternal},
		{"https://169.254.1.1", connectReachInternal},
		{"https://hub", connectReachInternal},
		{"https://hub.local", connectReachInternal},
		{"https://box.home.arpa", connectReachInternal},
		{"https://app.localhost", connectReachInternal},
		{"", connectReachInternal},
		{"::not a url", connectReachInternal},
	} {
		if got := connectReachOf(tc.origin); got != tc.want {
			t.Errorf("connectReachOf(%q) = %q, want %q", tc.origin, got, tc.want)
		}
	}
}

func TestConnectGuideFor(t *testing.T) {
	for _, tc := range []struct {
		origin      string
		mcp         string
		connections string
		missing     bool
	}{
		{"https://hub.example.org/", "https://hub.example.org/mcp", "https://hub.example.org/admin/#clients", false},
		{"http://127.0.0.1:9001", "http://127.0.0.1:9001/mcp", "http://127.0.0.1:9001/admin/#clients", true},
	} {
		g := connectGuideFor(tc.origin)
		if g.MCP != tc.mcp || g.Connections != tc.connections || g.Missing() != tc.missing {
			t.Errorf("connectGuideFor(%q) = %+v missing=%v", tc.origin, g, g.Missing())
		}
	}
}
