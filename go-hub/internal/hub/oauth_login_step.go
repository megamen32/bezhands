package hub

import (
	"crypto/hmac"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// oauthLoginStep marks the POST of the first consent screen. The owner asked
// for one order on every connect and reconnect: password, then the rights
// screen, then the redirect. The marker keeps that POST apart from a full
// authorization POST carrying the same fields.
const oauthLoginStep = "login"

// oauthRequestKeys are the authorize parameters carried from screen to screen.
var oauthRequestKeys = []string{"client_id", "connection_id", "connection_alias", "redirect_uri", "state", "scope", "code_challenge", "code_challenge_method", "resource"}

// adminCredentialOK is the single owner-credential check of the admin login
// and the first consent screen: the administrator password plus the MFA code
// when the security settings require one.
func (s *Server) adminCredentialOK(r *http.Request, password, mfaCode string) bool {
	return s.cfg.AdminPassword != "" && hmac.Equal([]byte(password), []byte(s.cfg.AdminPassword)) &&
		(!s.securityRequiresMFA() || s.verifyAdminMFARequest(r, mfaCode))
}

// startAdminSession signs the administrator session cookie for the browser
// that just proved the owner credential.
func (s *Server) startAdminSession(w http.ResponseWriter, r *http.Request) {
	expires := time.Now().Add(adminSessionTTL)
	http.SetCookie(w, &http.Cookie{
		Name:     adminSessionCookieName,
		Value:    s.signAdminSession(expires),
		Path:     "/",
		Expires:  expires,
		MaxAge:   int(adminSessionTTL.Seconds()),
		HttpOnly: true,
		Secure:   isSecureRequest(r) || strings.HasPrefix(s.origin(r), "https://"),
		SameSite: http.SameSiteLaxMode,
	})
}

// oauthAuthorizeLogin handles the password screen: a correct owner credential
// starts the administrator session and returns the browser to the same
// authorize request, which now renders the rights screen.
func (s *Server) oauthAuthorizeLogin(w http.ResponseWriter, r *http.Request) {
	loc := requestBrowserLanguage(r)
	if !s.oauthConsentSameOrigin(r) {
		writeOAuthAuthorizeError(w, r, http.StatusForbidden, map[string]any{"error": "access_denied", "error_description": "request origin is not allowed"})
		return
	}
	if !s.adminCredentialOK(r, r.PostForm.Get("password"), r.PostForm.Get("mfa_code")) {
		s.authAudit("admin_login_denied", r, map[string]any{"reason": "bad_password", "screen": "oauth_authorize"})
		if s.authFailureRateLimited(w, r) {
			return
		}
		s.renderOAuthPasswordPage(w, r, r.PostForm, loc.text("Incorrect password.", "Неверный пароль."))
		return
	}
	s.startAdminSession(w, r)
	s.authAudit("admin_login_ok", r, map[string]any{"auth_kind": "admin_password", "screen": "oauth_authorize"})
	back := url.Values{}
	for _, key := range oauthRequestKeys {
		if value := r.PostForm.Get(key); value != "" {
			back.Set(key, value)
		}
	}
	http.Redirect(w, r, "/oauth/authorize?"+back.Encode(), http.StatusSeeOther)
}

func (s *Server) renderOAuthPasswordPage(w http.ResponseWriter, r *http.Request, form url.Values, errMsg string) {
	loc := requestBrowserLanguage(r)
	var hidden strings.Builder
	for _, key := range oauthRequestKeys {
		hidden.WriteString(reconnectHidden(key, form.Get(key)))
	}
	hidden.WriteString(reconnectHidden("oauth_step", oauthLoginStep))
	mfa := ""
	if s.securityRequiresMFA() {
		mfa = `<label>` + loc.text("MFA code", "MFA-код") + ` <input type="text" name="mfa_code" inputmode="numeric" autocomplete="one-time-code"></label>`
	}
	errorNote := ""
	if errMsg != "" {
		errorNote = `<p class="error" role="alert">` + html.EscapeString(errMsg) + `</p>`
	}
	setOAuthConsentHeaders(w)
	loc.setHeaders(w)
	if errMsg != "" {
		w.WriteHeader(http.StatusUnauthorized)
	}
	_, _ = fmt.Fprint(w, `<!doctype html><html lang="`+string(loc)+`"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>`+loc.text("Sign in to BezHands", "Вход в BezHands")+`</title><style>`+adminLoginStyle+`.muted{margin:0 0 14px;color:#6e6e73;overflow-wrap:anywhere}.error{color:#d70015}</style></head><body><main class="card"><h1>`+loc.text("Sign in to BezHands", "Вход в BezHands")+`</h1><p class="muted">`+loc.text("Connection:", "Подключение:")+` `+html.EscapeString(form.Get("client_id"))+`</p><p class="muted">`+loc.text("Enter the owner password to review the permissions for this connection.", "Введите пароль владельца. Следующим шагом откроется экран прав подключения.")+`</p>`+errorNote+`<form method="POST" action="/oauth/authorize">`+hidden.String()+`<label>`+loc.text("Owner password", "Пароль владельца")+` <input type="password" name="password" autofocus required autocomplete="current-password"></label>`+mfa+`<button type="submit">`+loc.text("Continue", "Продолжить")+`</button></form></main>`+oauthSubmitOnce(loc)+`</body></html>`)
}

// oauthDenialText is the browser message the rights screen shows for a refused
// confirmation. The technical reason stays available to the audit log and
// the JSON answer of non-browser clients.
func oauthDenialText(loc browserLanguage, err error) string {
	restart := loc.text("The connection or its permissions changed while this page was open. Restart the connection.", "Подключение или его права изменились, пока была открыта страница. Начните подключение заново.")
	for text, message := range map[string]string{
		"choose one approved profile or custom permissions":                                                            loc.text("Choose either an approved profile or custom permissions.", "Выберите профиль или настройте права вручную — что-то одно."),
		"this connection must keep its administrator-assigned profile":                                                 loc.text("An administrator assigned a profile to this connection. Select that profile or keep the current permissions.", "Этому подключению назначен профиль администратором: выберите его или оставьте текущие права."),
		"approved profile is not available for this connection":                                                        loc.text("This profile is not available for this connection.", "Этот профиль недоступен для данного подключения."),
		"confirm that the fleet grant includes newly approved machines":                                                loc.text("This profile grants access to the entire fleet, including newly approved machines. Check the box to confirm.", "Этот профиль даёт доступ ко всему флоту, включая новые машины. Подтвердите флажком ниже."),
		"confirm that the fleet grant also applies to newly approved machines":                                         loc.text("Access to the entire fleet includes newly approved machines. Check the box to confirm.", "Доступ ко всему флоту включает новые машины. Подтвердите это флажком."),
		"connection has been revoked":                                                                                  loc.text("This connection has been revoked.", "Подключение отозвано."),
		"unrestricted commands can read and edit files; select Read + edit and Все доступные файлы to enable commands": loc.text("To run commands, select “Read and edit” and allow access to all available files.", "Для запуска команд выберите «Чтение и изменение» и «Все доступные файлы»."),
		"this OAuth request does not permit commands or file editing":                                                  loc.text("The application requested read-only access. It cannot run commands or edit files.", "Приложение запросило только чтение: команды и изменение файлов недоступны."),
		"this OAuth request does not permit file uploads":                                                              loc.text("The application requested read-only access. It cannot upload files.", "Приложение запросило только чтение: загрузка файлов недоступна."),
		"choose a file access level":                                                                                   loc.text("Choose a file access level.", "Выберите уровень доступа к файлам."),
		"choose where file access applies":                                                                             loc.text("Choose which machines the file permissions apply to.", "Выберите, на каких машинах действует доступ к файлам."),
		"the entire fleet is only available with Все доступные файлы; folder grants require selected machines":         loc.text("Access to the entire fleet requires access to all available files. To limit access to folders, select specific machines.", "Весь флот доступен только с вариантом «Все доступные файлы»; для отдельных папок выберите машины."),
		"select at least one verified machine":                                                                         loc.text("Select at least one verified machine.", "Выберите хотя бы одну подтверждённую машину."),
		"a selected machine is no longer verified or does not support selected-folder access":                          loc.text("A selected machine is no longer verified or does not support access limited to folders.", "Одна из выбранных машин не подтверждена или не поддерживает доступ по папкам."),
		"selected folders require canonical absolute paths, for example /srv/project":                                  loc.text("Enter absolute paths without “..” or extra slashes, such as /srv/project.", "Для папок указывайте абсолютные пути без «..» и лишних слэшей, например /srv/project."),
		"enter at least one absolute folder path for every selected machine":                                           loc.text("Enter at least one folder for each selected machine.", "Для каждой выбранной машины укажите хотя бы одну папку."),
		"selected machine does not enforce folder limits":                                                              loc.text("The selected machine does not enforce folder restrictions.", "Выбранная машина не поддерживает ограничения по папкам."),
		"selected machines do not expose the requested tools":                                                          loc.text("The requested tools are not available on the selected machines.", "На выбранных машинах нет запрошенных инструментов."),
		"file transfer requires canonical absolute folder paths below the filesystem root":                             loc.text("Enter absolute paths to folders below the filesystem root, such as /srv/project.", "Для передачи файлов указывайте абсолютные пути папок, например /srv/project."),
		"specify at least one folder for each selected file transfer action":                                           loc.text("Enter at least one folder for each selected file transfer action.", "Для каждого выбранного действия укажите хотя бы одну папку."),
		"choose an existing bounded profile that can be delegated":                                                     loc.text("Choose an existing profile that this connection can grant.", "Выберите существующий профиль, который можно передавать."),
		"operation history unavailable; no change applied":                                                             loc.text("The operation history is unavailable. Permissions were not changed. Try again later.", "Журнал операций недоступен, права не изменены. Повторите позже."),
		"unknown file access level":                                                                                    loc.text("Unknown file access level.", "Неизвестный уровень доступа к файлам."),
		"folders need a file access level":                                                                             loc.text("Choose a file access level for the folders.", "Для папок выберите уровень доступа к файлам."),
		"commands need file editing and all files":                                                                     loc.text("Commands require permission to read and edit all available files. Folder restrictions do not apply to commands.", "Для запуска команд нужны «читать и изменять» и «все файлы»: папки не ограничивают команды."),
		"folders must be canonical absolute paths below the filesystem root":                                           loc.text("Enter absolute folder paths without “..” or extra slashes, such as /srv/project.", "Папки — абсолютные пути без «..» и лишних слэшей, например /srv/project."),
		"a selected machine is no longer verified":                                                                     loc.text("One of the machines is no longer verified. Reload the page.", "Одна из машин больше не подтверждена. Обновите страницу."),
		"a selected machine does not enforce folder limits":                                                            loc.text("One of the selected machines does not enforce folder restrictions.", "Одна из машин не поддерживает ограничение по папкам."),
		"enter at least one folder for a folder limit":                                                                 loc.text("Enter at least one folder.", "Укажите хотя бы одну папку."),
		"select at least one machine or the new machines":                                                              loc.text("Select at least one machine or include new machines in the fleet.", "Выберите хотя бы одну машину или включите новые машины флота."),
		"previous OAuth grants could not be safely replaced; no consent change applied":                                loc.text("The previous connection credentials could not be replaced. Restart the connection.", "Не удалось заменить прежние ключи подключения. Повторите подключение."),
	} {
		if err.Error() == text {
			return message
		}
	}
	if errors.Is(err, errOAuthReconnectChanged) {
		return restart
	}
	return loc.text("The connection could not be approved. Restart the connection.", "Не удалось подтвердить подключение. Начните подключение заново.")
}
