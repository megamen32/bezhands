package hub

import (
	"net/netip"
	"net/url"
	"strings"
)

// connectReach says whether ChatGPT and Claude on the web can reach a Hub
// address. They run on their own servers, so they need public HTTPS.
type connectReach string

const (
	connectReachPublic   connectReach = "public"
	connectReachNoHTTPS  connectReach = "no_https"
	connectReachInternal connectReach = "internal"
)

var internalHostSuffixes = []string{".localhost", ".local", ".lan", ".internal", ".home.arpa", ".intranet", ".corp"}

// cgnat covers carrier-grade NAT and overlay networks such as Tailscale:
// private to the outside world even though netip calls them global.
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

func connectReachOf(origin string) connectReach {
	u, err := url.Parse(strings.TrimSpace(origin))
	if err != nil || u.Hostname() == "" {
		return connectReachInternal
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if addr, err := netip.ParseAddr(host); err == nil {
		if !addr.IsGlobalUnicast() || addr.IsPrivate() || cgnat.Contains(addr.Unmap()) {
			return connectReachInternal
		}
	} else if host == "localhost" || !strings.Contains(host, ".") || hasAnySuffix(host, internalHostSuffixes) {
		return connectReachInternal
	}
	if u.Scheme != "https" {
		return connectReachNoHTTPS
	}
	return connectReachPublic
}

func hasAnySuffix(value string, suffixes []string) bool {
	for _, suffix := range suffixes {
		if strings.HasSuffix(value, suffix) {
			return true
		}
	}
	return false
}

// connectGuide holds every value the /connect page shows. All of it is public:
// addresses of this Hub only, never a password or token.
type connectGuide struct {
	Origin      string
	MCP         string
	Panel       string
	Connections string
	OAuthMeta   string
	OpenAPI     string
	Manifest    string
	Reach       connectReach
}

func (g connectGuide) Missing() bool { return g.Reach != connectReachPublic }

func connectGuideFor(origin string) connectGuide {
	origin = strings.TrimRight(origin, "/")
	return connectGuide{
		Origin:      origin,
		MCP:         origin + "/mcp",
		Panel:       origin + "/admin/",
		Connections: origin + "/admin/#clients",
		OAuthMeta:   origin + "/.well-known/oauth-authorization-server",
		OpenAPI:     origin + "/actions/openapi.yaml",
		Manifest:    origin + "/connect.json",
		Reach:       connectReachOf(origin),
	}
}
