package hub

import (
	"errors"
	"html"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const secretIngressMaxBodyBytes = 64 << 10

func (s *Server) secretIngress(w http.ResponseWriter, r *http.Request) {
	setSecretIngressHeaders(w)
	lang := browserPageLanguage(w, r)
	if s.secretStoreErr != nil || s.secretStore == nil {
		writeSecretIngressMessage(w, http.StatusServiceUnavailable, lang.text("Secret input is temporarily unavailable.", "Ввод секрета временно недоступен."))
		return
	}
	token := strings.Trim(strings.TrimPrefix(r.URL.Path, "/secret-input/"), "/")
	if token == "" || strings.Contains(token, "/") {
		writeSecretIngressMessage(w, http.StatusNotFound, lang.text("Secret input request was not found.", "Запрос на ввод секрета не найден."))
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.secretIngressForm(w, lang, token)
	case http.MethodPost:
		contentType := strings.ToLower(strings.TrimSpace(strings.SplitN(r.Header.Get("Content-Type"), ";", 2)[0]))
		if contentType != "application/x-www-form-urlencoded" && contentType != "multipart/form-data" {
			writeSecretIngressMessage(w, http.StatusUnsupportedMediaType, lang.text("Secret input was not accepted.", "Не удалось принять секрет."))
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, secretIngressMaxBodyBytes)
		if err := r.ParseForm(); err != nil {
			writeSecretIngressMessage(w, http.StatusBadRequest, lang.text("Secret input was not accepted.", "Не удалось принять секрет."))
			return
		}
		value := r.PostFormValue("value")
		if value == "" {
			writeSecretIngressMessage(w, http.StatusBadRequest, lang.text("Secret input was not accepted.", "Не удалось принять секрет."))
			return
		}
		if _, err := s.secretStore.ConsumeRequest(token, value); err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, ErrSecretRequestConsumed) || errors.Is(err, ErrSecretRequestExpired) || errors.Is(err, ErrSecretNotFound) {
				status = http.StatusGone
			}
			writeSecretIngressMessage(w, status, lang.text("Secret input was not accepted.", "Не удалось принять секрет."))
			return
		}
		s.kickForOwnerLogins()
		writeSecretIngressMessage(w, http.StatusOK, lang.text("Secret accepted. You may close this page.", "Секрет принят. Можно закрыть эту страницу."))
	default:
		w.Header().Set("Allow", "GET, POST")
		writeSecretIngressMessage(w, http.StatusMethodNotAllowed, lang.text("Method not allowed.", "Метод запроса не поддерживается."))
	}
}

func (s *Server) secretIngressForm(w http.ResponseWriter, lang browserLocale, token string) {
	page, err := os.ReadFile(filepath.Join(s.cfg.PublicDir, "secret-input", "index.html"))
	if err != nil {
		writeSecretIngressMessage(w, http.StatusNotFound, lang.text("Secret input page was not found.", "Страница ввода секрета не найдена."))
		return
	}
	page = localizeSecretIngressForm(lang, page)
	if meta, ok := s.secretStore.PeekRequestByToken(token); ok {
		page = withSecretRequestDescription(page, meta)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(page)
}

func setSecretIngressHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; form-action 'self'; style-src 'unsafe-inline'")
}

func writeSecretIngressMessage(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(message + "\n"))
}

// withSecretRequestDescription tells the human what the value is for: label,
// sites/apps and account, and whether it will be remembered. All text is escaped.
func withSecretRequestDescription(page []byte, meta SecretMeta) []byte {
	const anchor = "</h1>"
	parts := []string{"<p><strong>" + html.EscapeString(meta.Label) + "</strong>"}
	if len(meta.Scope) > 0 {
		parts = append(parts, " · "+html.EscapeString(strings.Join(meta.Scope, ", ")))
	}
	if meta.Account != "" {
		parts = append(parts, " · "+html.EscapeString(meta.Account))
	}
	parts = append(parts, "</p>")
	return []byte(strings.Replace(string(page), anchor, anchor+strings.Join(parts, ""), 1))
}

// Translate the packaged form before inserting any request metadata.
var secretIngressRussian = strings.NewReplacer(
	`lang="en"`, `lang="ru"`,
	"Secure input", "Ввод секрета",
	"Enter the requested value once. This page does not display it after submission.",
	"Введите запрошенное значение один раз. После отправки оно не отображается на этой странице.",
	">Value</label>", ">Значение</label>",
	"Submit securely", "Отправить безопасно",
)

func localizeSecretIngressForm(lang browserLocale, page []byte) []byte {
	if lang == browserRussian {
		return []byte(secretIngressRussian.Replace(string(page)))
	}
	return page
}
