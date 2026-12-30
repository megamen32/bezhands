package hub

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBrowserLanguageOverHTTP(t *testing.T) {
	s := newSecretTestServer(t)
	server := httptest.NewServer(s.Handler())
	defer server.Close()
	for _, tc := range []struct {
		path, preference, language, text string
	}{
		{"/admin/login", "en", "en", "Administrator password"},
		{"/admin/login", "ru", "ru", "Пароль администратора"},
		{"/admin/login", "fr, en;q=0.4, ru-RU;q=0.8", "ru", "Пароль администратора"},
		{"/admin/login", "ru;q=0, fr", "en", "Administrator password"},
		{"/admin/login", "", "en", "Administrator password"},
		{"/secret-input/", "en", "en", "Secret input request was not found."},
		{"/secret-input/", "ru", "ru", "Запрос на ввод секрета не найден."},
	} {
		t.Run(tc.path+"/"+tc.preference, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, server.URL+tc.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Accept-Language", tc.preference)
			res, err := server.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			body, err := io.ReadAll(res.Body)
			if err != nil {
				t.Fatal(err)
			}
			status := http.StatusOK
			if tc.path == "/secret-input/" {
				status = http.StatusNotFound
			}
			if res.StatusCode != status || !strings.Contains(string(body), tc.text) {
				t.Fatalf("status %d, want %d and visible text %q", res.StatusCode, status, tc.text)
			}
			if res.Header.Get("Content-Language") != tc.language || !strings.Contains(res.Header.Get("Vary"), "Accept-Language") {
				t.Fatalf("incorrect language metadata: %v", res.Header)
			}
			if tc.path == "/admin/login" && !strings.Contains(string(body), `<html lang="`+tc.language+`">`) {
				t.Fatalf("HTML does not declare language %q", tc.language)
			}
		})
	}
}
