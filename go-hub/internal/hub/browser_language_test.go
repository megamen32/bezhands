package hub

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestHubBrowserLanguage(t *testing.T) {
	const origin = "https://hub.example"
	const password = "browser-fixture"
	s := New(Config{ConfigDir: t.TempDir(), PublicDir: "../../../public", PublicOrigin: origin, MCPResource: origin, AdminPassword: password, OAuthClientSecret: "fixture-signing"})
	t.Cleanup(func() { _ = s.Close() })
	q := url.Values{
		"response_type": {"code"}, "client_id": {"language-test"},
		"redirect_uri": {"https://chat.openai.com/aip/g-123/oauth/callback"},
		"resource":     {origin}, "scope": {"gptadmin.read gptadmin.exec"},
		"code_challenge": {pkceChallenge(strings.Repeat("a", 43))}, "code_challenge_method": {"S256"},
	}
	registerOAuthFixture(s, q)
	_, token, err := s.secretStore.CreateRequest("test", "Fixture label", "TEST_VALUE", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		header, lang, login, consent, secret, unavailable, owner, denied, root string
	}{
		{"en-US,en;q=0.9", "en", "Sign in to BezHands", "Connect to BezHands", "Secure input", "Secret input was not accepted", "Full owner access", "Could not connect to BezHands", "Root permissions"},
		{"ru-RU, en;q=0.8", "ru", "Вход в BezHands", "Подключение к BezHands", "Ввод секрета", "Не удалось принять секрет", "Полный доступ владельца", "Не удалось подключиться к BezHands", "Разрешения root"},
		{"de, ru;q=0", "en", "Sign in to BezHands", "Connect to BezHands", "Secure input", "Secret input was not accepted", "Full owner access", "Could not connect to BezHands", "Root permissions"},
	} {
		t.Run(tc.header, func(t *testing.T) {
			request := func(method, path, body string) *http.Request {
				r := httptest.NewRequest(method, origin+path, strings.NewReader(body))
				r.Header.Set("Accept", "text/html")
				r.Header.Set("Accept-Language", tc.header)
				if method == http.MethodPost {
					r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				}
				return r
			}
			check := func(r *http.Request, status int, markers ...string) *httptest.ResponseRecorder {
				t.Helper()
				w := httptest.NewRecorder()
				s.Handler().ServeHTTP(w, r)
				if w.Code != status || w.Header().Get("Content-Language") != tc.lang {
					t.Fatalf("%s: status=%d, Content-Language=%q", r.URL.Path, w.Code, w.Header().Get("Content-Language"))
				}
				for _, marker := range markers {
					if !strings.Contains(w.Body.String(), marker) {
						t.Errorf("%s: missing %q", r.URL.Path, marker)
					}
				}
				return w
			}
			authorize := "/oauth/authorize?" + q.Encode()
			langMarker := `<html lang="` + tc.lang + `"`
			check(request(http.MethodGet, authorize, ""), http.StatusOK, langMarker, tc.login)
			form := url.Values{"oauth_step": {"login"}, "password": {password}}
			for key, values := range q {
				form[key] = values
			}
			login := request(http.MethodPost, "/oauth/authorize", form.Encode())
			login.Header.Set("Origin", origin)
			w := httptest.NewRecorder()
			s.Handler().ServeHTTP(w, login)
			if w.Code != http.StatusSeeOther {
				t.Fatalf("password step did not redirect: HTTP %d", w.Code)
			}
			next := request(http.MethodGet, authorize, "")
			for _, cookie := range w.Result().Cookies() {
				next.AddCookie(cookie)
			}
			check(next, http.StatusOK, langMarker, tc.consent, `name="consent"`, tc.owner)
			check(request(http.MethodGet, "/secret-input/"+token, ""), http.StatusOK, langMarker, tc.secret, "Fixture label")
			check(request(http.MethodPost, "/secret-input/invalid", "value=fixture"), http.StatusGone, tc.unavailable)
			check(request(http.MethodGet, "/admin/root/", ""), http.StatusOK, langMarker, tc.root)
			badQuery := copyOAuthForm(q)
			badQuery.Set("redirect_uri", "https://unregistered.example/callback")
			badPath := "/oauth/authorize?" + badQuery.Encode()
			check(request(http.MethodGet, badPath, ""), http.StatusBadRequest, langMarker, tc.denied)
			wire := request(http.MethodGet, badPath, "")
			wire.Header.Set("Accept", "application/json")
			wireResponse := httptest.NewRecorder()
			s.Handler().ServeHTTP(wireResponse, wire)
			if wireResponse.Code != http.StatusBadRequest || wireResponse.Header().Get("Content-Language") != "" ||
				!strings.Contains(wireResponse.Body.String(), `"error":"invalid_request"`) {
				t.Fatalf("OAuth JSON error changed: %d %s", wireResponse.Code, wireResponse.Body.String())
			}
		})
	}
}
