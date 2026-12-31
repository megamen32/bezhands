package hub

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func TestBrowserLanguageOverHTTP(t *testing.T) {
	s := New(Config{
		ConfigDir: t.TempDir(), PublicDir: filepath.Join("..", "..", "..", "public"),
		AdminPassword: "test-password", OAuthClientSecret: "test-oauth-secret",
		CtlToken: "test-control", ShellToken: "test-shell",
		PublicOrigin: "https://hub.example", MCPResource: "https://hub.example",
	})
	t.Cleanup(func() { _ = s.Close() })
	server := httptest.NewServer(s.Handler())
	defer server.Close()
	client := server.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	registration, err := client.Post(server.URL+"/register", "application/json",
		strings.NewReader(`{"redirect_uris":["https://app.example/callback"],"client_name":"QA"}`))
	if err != nil {
		t.Fatal(err)
	}
	registrationBody, err := io.ReadAll(registration.Body)
	registration.Body.Close()
	if err != nil || registration.StatusCode != http.StatusCreated {
		t.Fatalf("register: HTTP %d: %s (%v)", registration.StatusCode, registrationBody, err)
	}
	clientID := firstString(decodeJSONObject(t, string(registrationBody)), "client_id")
	query := url.Values{
		"client_id": {clientID}, "redirect_uri": {"https://app.example/callback"},
		"resource": {"https://hub.example"}, "scope": {"gptadmin.read gptadmin.exec"},
		"code_challenge": {strings.Repeat("a", 43)}, "code_challenge_method": {"S256"},
	}
	authorize := "/authorize?" + query.Encode()
	login, err := client.PostForm(server.URL+"/admin/login", url.Values{"password": {"test-password"}})
	if err != nil {
		t.Fatal(err)
	}
	login.Body.Close()
	if login.StatusCode != http.StatusFound || len(login.Cookies()) == 0 {
		t.Fatalf("sign-in failed: HTTP %d", login.StatusCode)
	}
	for _, tc := range []struct {
		path, preference, language, text string
		status                           int
		cookie                           *http.Cookie
	}{
		{"/admin/login", "en", "en", "Administrator password", 200, nil},
		{"/admin/login", "ru", "ru", "Пароль администратора", 200, nil},
		{"/admin/login", "fr, en;q=0.4, ru-RU;q=0.8", "ru", "Пароль администратора", 200, nil},
		{"/admin/login", "ru;q=0, fr", "en", "Administrator password", 200, nil},
		{"/admin/login", "", "en", "Administrator password", 200, nil},
		{authorize, "en", "en", "Owner password", 200, nil},
		{authorize, "ru", "ru", "Пароль владельца", 200, nil},
		{authorize, "en", "en", "Permissions for the new connection", 200, login.Cookies()[0]},
		{authorize, "ru", "ru", "Права нового подключения", 200, login.Cookies()[0]},
		{"/connect", "en", "en", "Connect your AI to BezHands", 200, nil},
		{"/connect", "ru", "ru", "Подключите свой ИИ к BezHands", 200, nil},
		{"/admin/root/", "en", "en", "Root approvals", 200, nil},
		{"/admin/root/", "ru", "ru", "Разрешения root", 200, nil},
		{"/secret-input/form", "en", "en", "Secure input", 200, nil},
		{"/secret-input/form", "ru", "ru", "Ввод секрета", 200, nil},
		{"/secret-input/", "en", "en", "Secret input request was not found.", 404, nil},
		{"/secret-input/", "ru", "ru", "Запрос на ввод секрета не найден.", 404, nil},
		{"/oauth/child-callback/fixture", "en", "en", "Invalid authorization callback.", 400, nil},
		{"/oauth/child-callback/fixture", "ru", "ru", "Неверный ответ от сервиса авторизации.", 400, nil},
	} {
		t.Run(tc.path+"/"+tc.preference, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, server.URL+tc.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Accept-Language", tc.preference)
			req.Header.Set("Accept", "text/html")
			if tc.cookie != nil {
				req.AddCookie(tc.cookie)
			}
			res, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			body, err := io.ReadAll(res.Body)
			if err != nil {
				t.Fatal(err)
			}
			if res.StatusCode != tc.status || !strings.Contains(string(body), tc.text) {
				t.Fatalf("status %d, want %d and visible text %q", res.StatusCode, tc.status, tc.text)
			}
			if res.Header.Get("Content-Language") != tc.language || !strings.Contains(res.Header.Get("Vary"), "Accept-Language") {
				t.Fatalf("incorrect language metadata: %v", res.Header)
			}
			if strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") && !strings.Contains(string(body), `<html lang="`+tc.language+`">`) {
				t.Fatalf("HTML does not declare language %q", tc.language)
			}
		})
	}

	// JSON consumers do not get translated errors or language headers.
	var reference string
	for _, preference := range []string{"en", "ru"} {
		req, err := http.NewRequest(http.MethodGet, server.URL+"/authorize?client_id=unknown", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Accept-Language", preference)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), `"error":"invalid_client"`) ||
			res.Header.Get("Content-Language") != "" || (reference != "" && reference != string(body)) {
			t.Fatalf("language affected the OAuth JSON response: HTTP %d %s (%v)", res.StatusCode, body, err)
		}
		reference = string(body)
	}
}
