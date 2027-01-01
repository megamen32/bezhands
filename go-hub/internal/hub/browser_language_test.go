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
	s := New(Config{ConfigDir: t.TempDir(), PublicDir: "../../../public", PublicOrigin: origin, AdminPassword: password, OAuthClientSecret: "fixture-signing"})
	t.Cleanup(func() { _ = s.Close() })
	q := url.Values{
		"response_type": {"code"}, "client_id": {"language-test"},
		"redirect_uri": {"https://chat.openai.com/aip/g-123/oauth/callback"},
	}
	registerOAuthFixture(s, q)
	_, token, err := s.secretStore.CreateRequest("test", "Fixture label", "TEST_VALUE", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		header, lang, login, consent, secret, unavailable string
	}{
		{"en-US,en;q=0.9", "en", "Sign in to BezHands", "Connect to BezHands", "Secure input", "Secret request"},
		{"ru-RU, en;q=0.8", "ru", "Вход в BezHands", "Подключение к BezHands", "Ввод секрета", "Запрос секрета"},
		{"de, ru;q=0", "en", "Sign in to BezHands", "Connect to BezHands", "Secure input", "Secret request"},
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
			langMarker := \`<html lang="\` + tc.lang + \`"\`
			check(request(http.MethodGet, authorize, ""), http.StatusOK, langMarker, tc.login)
			form := url.Values{"oauth_step": {"login"}, "password": {password}}
			for key, values := range q {
				form[key] = values
			}
			login := request(http.MethodPost, "/oauth/authorize", form.Encode())
			login.Header.Set("Origin", origin)
			w := httptest.NewRecorder()
			s.Handler().ServeHTTP(w, login)
			next := request(http.MethodGet, authorize, "")
			for _, cookie := range w.Result().Cookies() {
				next.AddCookie(cookie)
			}
			check(next, http.StatusOK, langMarker, tc.consent, \`name="consent"\`)
			check(request(http.MethodGet, "/secret-input/"+token, ""), http.StatusOK, langMarker, tc.secret, "Fixture label")
			check(request(http.MethodGet, "/secret-input/invalid", ""), http.StatusGone, tc.unavailable)
		})
	}
}
