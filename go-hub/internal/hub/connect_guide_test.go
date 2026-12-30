package hub

import (
	"bytes"
	"net/netip"
	"regexp"
	"strings"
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

func renderConnectGuide(t *testing.T, origin string) string {
	t.Helper()
	var page bytes.Buffer
	if err := connectGuidePage[browserRussian].Execute(&page, connectGuideFor(origin)); err != nil {
		t.Fatal(err)
	}
	return page.String()
}

var passwordAsk = regexp.MustCompile(`(?:введите|войдите с) парол\pL* администратора`)

func TestConnectGuideLinksEveryPasswordAskToItsExplanation(t *testing.T) {
	page := renderConnectGuide(t, "https://hub.example.org")
	asks := passwordAsk.FindAllStringIndex(page, -1)
	if len(asks) < 3 {
		t.Fatalf("want a password ask in each of the three AI steps, got %d", len(asks))
	}
	for _, ask := range asks {
		nearby := page[ask[1]:min(len(page), ask[1]+400)]
		if !strings.Contains(nearby, `href="#admin-password"`) || !strings.Contains(nearby, "задали при установке") {
			t.Errorf("password ask without link: %q", page[ask[0]:min(len(page), ask[1]+400)])
		}
	}
	if !strings.Contains(page, `<section class="card after" id="admin-password">`) {
		t.Error("password block has no anchor")
	}
}

// TestConnectGuideChatgptStepsFollowTheSite freezes the words of
// became.bezrabotnyi.com/#/chatgpt: the plugins path and the named plans,
// with developer mode kept as one folded line.
func TestConnectGuideChatgptStepsFollowTheSite(t *testing.T) {
	page := renderConnectGuide(t, "https://hub.example.org")
	start := strings.Index(page, `data-ai="chatgpt"`)
	if start < 0 {
		t.Fatal("no chatgpt section")
	}
	steps := page[start : start+strings.Index(page[start:], "</section>")]
	for _, want := range []string{
		"В ChatGPT откройте страницу «Плагины» (Plugins), нажмите «+» и выберите «Добавить свой MCP-сервер» (Add custom MCP server).",
		"Что нужно: ChatGPT Business, Enterprise или Edu и сайт chatgpt.com в браузере компьютера.",
		"Свои MCP-подключения OpenAI разрешает только на этих планах и только в браузере, не в приложении на телефоне",
		"В поле «Аутентификация» (Authentication) выберите OAuth. Подтвердите, что понимаете риск (I understand and want to continue), и нажмите «Создать» (Create).",
		"«URL сервера» (Server URL)",
	} {
		if !strings.Contains(steps, want) {
			t.Errorf("chatgpt steps miss %q", want)
		}
	}
	folded := regexp.MustCompile(`(?s)<details[^>]*>.*?</details>`).FindAllString(steps, -1)
	dev := 0
	for _, block := range folded {
		if strings.Contains(block, "Режим разработчика") {
			dev++
		}
	}
	if dev != 1 {
		t.Fatalf("want developer mode as one folded line, got %d in %d blocks", dev, len(folded))
	}
	outside := steps
	for _, block := range folded {
		outside = strings.Replace(outside, block, "", 1)
	}
	if strings.Contains(outside, "Режим разработчика") {
		t.Error("developer mode appears outside the folded line")
	}
}

func TestConnectGuideExplainsHubAndGivesTwoLookOnlyRequests(t *testing.T) {
	page := renderConnectGuide(t, "https://hub.example.org")
	for _, want := range []string{
		"Хаб — это BezHands на вашем сервере: через него ИИ видит ваши компьютеры",
		"Покажи, какие машины подключены к BezHands. Ничего не изменяй.",
		"Мой сервер перестал отвечать.",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page misses %q", want)
		}
	}
	for _, secret := range []string{"ADMIN_PASSWORD=", "Bearer ", "access_token", "client_secret"} {
		if strings.Contains(page, secret) {
			t.Errorf("page shows secret-like %q", secret)
		}
	}
}
