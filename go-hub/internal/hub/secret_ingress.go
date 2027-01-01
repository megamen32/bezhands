package hub

import (
	"bytes"
	"errors"
	"html/template"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const secretIngressMaxBodyBytes = 64 << 10

func (s *Server) secretIngress(w http.ResponseWriter, r *http.Request) {
	loc := requestBrowserLanguage(r)
	loc.setHeaders(w)
	setSecretIngressHeaders(w)
	if s.secretStoreErr != nil || s.secretStore == nil {
		writeSecretIngressMessage(w, http.StatusServiceUnavailable, loc.text("Secret input is temporarily unavailable.", "Ввод секрета временно недоступен."))
		return
	}
	token := strings.Trim(strings.TrimPrefix(r.URL.Path, "/secret-input/"), "/")
	if token == "" || strings.Contains(token, "/") {
		writeSecretIngressMessage(w, http.StatusNotFound, loc.text("Secret input request was not found.", "Запрос на ввод секрета не найден."))
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.secretIngressForm(w, loc, token)
	case http.MethodPost:
		contentType := strings.ToLower(strings.TrimSpace(strings.SplitN(r.Header.Get("Content-Type"), ";", 2)[0]))
		if contentType != "application/x-www-form-urlencoded" && contentType != "multipart/form-data" {
			writeSecretIngressMessage(w, http.StatusUnsupportedMediaType, loc.text("Secret input was not accepted.", "Не удалось принять секрет."))
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, secretIngressMaxBodyBytes)
		if err := r.ParseForm(); err != nil {
			writeSecretIngressMessage(w, http.StatusBadRequest, loc.text("Secret input was not accepted.", "Не удалось принять секрет."))
			return
		}
		value := r.PostFormValue("value")
		if value == "" {
			writeSecretIngressMessage(w, http.StatusBadRequest, loc.text("Secret input was not accepted.", "Не удалось принять секрет."))
			return
		}
		if _, err := s.secretStore.ConsumeRequest(token, value); err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, ErrSecretRequestConsumed) || errors.Is(err, ErrSecretRequestExpired) || errors.Is(err, ErrSecretNotFound) {
				status = http.StatusGone
			}
			writeSecretIngressMessage(w, status, loc.text("Secret input was not accepted.", "Не удалось принять секрет."))
			return
		}
		s.kickForOwnerLogins()
		writeSecretIngressMessage(w, http.StatusOK, loc.text("Secret accepted. You may close this page.", "Секрет принят. Эту страницу можно закрыть."))
	default:
		w.Header().Set("Allow", "GET, POST")
		writeSecretIngressMessage(w, http.StatusMethodNotAllowed, loc.text("Method not allowed.", "Метод запроса не поддерживается."))
	}
}

func (s *Server) secretIngressForm(w http.ResponseWriter, loc browserLanguage, token string) {
	page, err := os.ReadFile(filepath.Join(s.cfg.PublicDir, "secret-input", "index.html"))
	if err != nil {
		writeSecretIngressMessage(w, http.StatusNotFound, loc.text("Secret input page was not found.", "Страница ввода секрета не найдена."))
		return
	}
	meta, _ := s.secretStore.PeekRequestByToken(token)
	rendered, err := renderSecretInput(page, loc, meta)
	if err != nil {
		writeSecretIngressMessage(w, http.StatusInternalServerError, loc.text("The secret input page could not be displayed.", "Не удалось открыть страницу ввода секрета."))
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(rendered)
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

// The packaged template owns the markup; values, including the request
// label, account and scope, are escaped by html/template.
func renderSecretInput(page []byte, loc browserLanguage, meta SecretMeta) ([]byte, error) {
	t, err := template.New("secret-input").Parse(string(page))
	if err != nil {
		return nil, err
	}
	data := struct {
		Language                           browserLanguage
		Title, Instructions, Value, Submit string
		Label, Scope, Account              string
	}{
		loc,
		loc.text("Secure input", "Ввод секрета"),
		loc.text("Enter the requested value once. This page does not display it after submission.", "Введите запрошенное значение один раз. После отправки оно не отображается на странице."),
		loc.text("Value", "Значение"),
		loc.text("Submit securely", "Безопасно отправить"),
		meta.Label, strings.Join(meta.Scope, ", "), meta.Account,
	}
	var out bytes.Buffer
	err = t.Execute(&out, data)
	return out.Bytes(), err
}
