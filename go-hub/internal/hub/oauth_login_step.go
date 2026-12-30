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
	if !s.oauthConsentSameOrigin(r) {
		writeOAuthAuthorizeResponse(w, r, http.StatusForbidden, map[string]any{"error": "access_denied", "error_description": "request origin is not allowed"})
		return
	}
	if !s.adminCredentialOK(r, r.PostForm.Get("password"), r.PostForm.Get("mfa_code")) {
		s.authAudit("admin_login_denied", r, map[string]any{"reason": "bad_password", "screen": "oauth_authorize"})
		if s.authFailureRateLimited(w, r) {
			return
		}
		s.renderOAuthPasswordPage(w, r, r.PostForm, browserLanguage(r).text("Incorrect password.", "Неверный пароль."))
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
	lang := browserPageLanguage(w, r)
	var hidden strings.Builder
	for _, key := range oauthRequestKeys {
		hidden.WriteString(reconnectHidden(key, form.Get(key)))
	}
	hidden.WriteString(reconnectHidden("oauth_step", oauthLoginStep))
	mfa := ""
	if s.securityRequiresMFA() {
		mfa = `<label>` + lang.text("MFA code", "MFA-код") + ` <input type="text" name="mfa_code" inputmode="numeric" autocomplete="one-time-code"></label>`
	}
	errorNote := ""
	if errMsg != "" {
		errorNote = `<p class="error" role="alert">` + html.EscapeString(errMsg) + `</p>`
	}
	setOAuthConsentHeaders(w)
	if errMsg != "" {
		w.WriteHeader(http.StatusUnauthorized)
	}
	_, _ = fmt.Fprint(w, `<!doctype html><html `+`lang="`+string(lang)+`"`+`><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>`+lang.text("Sign in to BezHands", "Вход в BezHands")+`</title><style>`+adminLoginStyle+`.muted{margin:0 0 14px;color:#6e6e73;overflow-wrap:anywhere}.error{color:#d70015}</style></head><body><main class="card"><h1>`+lang.text("Sign in to BezHands", "Вход в BezHands")+`</h1><p class="muted">`+lang.text("Connection:", "Подключение:")+` `+html.EscapeString(form.Get("client_id"))+`</p><p class="muted">`+lang.text("Enter the owner password. You’ll review the connection’s permissions on the next screen.", "Введите пароль владельца. Следующим шагом откроется экран прав подключения.")+`</p>`+errorNote+`<form method="POST" action="/oauth/authorize">`+hidden.String()+`<label>`+lang.text("Owner password", "Пароль владельца")+` <input type="password" name="password" autofocus required autocomplete="current-password"></label>`+mfa+`<button type="submit">`+lang.text("Continue", "Продолжить")+`</button></form></main>`+oauthSubmitOnce(lang)+`</body></html>`)
}

// oauthDenialText is the message the rights screen shows for a refused
// confirmation. The technical reason stays available to the audit log and
// the JSON answer of non-browser clients.
func oauthDenialText(lang browserLocale, err error) string {
	restart := lang.text("The connection or its permissions changed while this page was open. Start the connection again.", "Подключение или его права изменились, пока была открыта страница. Начните подключение заново.")
	for text, russian := range map[string]string{
		"choose one approved profile or custom permissions":                                                            lang.text("Choose a profile or set permissions manually, not both.", "Выберите профиль или настройте права вручную — что-то одно."),
		"this connection must keep its administrator-assigned profile":                                                 lang.text("An administrator assigned a profile to this connection. Select that profile or keep the current permissions.", "Этому подключению назначен профиль администратором: выберите его или оставьте текущие права."),
		"approved profile is not available for this connection":                                                        lang.text("This profile is not available for this connection.", "Этот профиль недоступен для данного подключения."),
		"confirm that the fleet grant includes newly approved machines":                                                lang.text("This profile grants access to the entire fleet, including new machines. Check the box below to confirm.", "Этот профиль даёт доступ ко всему флоту, включая новые машины. Подтвердите флажком ниже."),
		"confirm that the fleet grant also applies to newly approved machines":                                         lang.text("Fleet-wide access includes new machines. Check the box to confirm.", "Доступ ко всему флоту включает новые машины. Подтвердите это флажком."),
		"connection has been revoked":                                                                                  lang.text("This connection has been revoked.", "Подключение отозвано."),
		"unrestricted commands can read and edit files; select Read + edit and Все доступные файлы to enable commands": lang.text("To run commands, select “Read and edit” and “All accessible files.”", "Для запуска команд выберите «Чтение и изменение» и «Все доступные файлы»."),
		"this OAuth request does not permit commands or file editing":                                                  lang.text("The application requested read-only access. It cannot run commands or edit files.", "Приложение запросило только чтение: команды и изменение файлов недоступны."),
		"this OAuth request does not permit file uploads":                                                              lang.text("The application requested read-only access. It cannot upload files.", "Приложение запросило только чтение: загрузка файлов недоступна."),
		"choose a file access level":                                                                                   lang.text("Choose a level of file access.", "Выберите уровень доступа к файлам."),
		"choose where file access applies":                                                                             lang.text("Choose which machines file access applies to.", "Выберите, на каких машинах действует доступ к файлам."),
		"the entire fleet is only available with Все доступные файлы; folder grants require selected machines":         lang.text("Fleet-wide access requires “All accessible files.” To grant access to specific folders, select the machines first.", "Весь флот доступен только с вариантом «Все доступные файлы»; для отдельных папок выберите машины."),
		"select at least one verified machine":                                                                         lang.text("Select at least one approved machine.", "Выберите хотя бы одну подтверждённую машину."),
		"a selected machine is no longer verified or does not support selected-folder access":                          lang.text("One selected machine is not approved or does not support folder-level access.", "Одна из выбранных машин не подтверждена или не поддерживает доступ по папкам."),
		"selected folders require canonical absolute paths, for example /srv/project":                                  lang.text("Use absolute folder paths without “..” or extra slashes, for example /srv/project.", "Для папок указывайте абсолютные пути без «..» и лишних слэшей, например /srv/project."),
		"enter at least one absolute folder path for every selected machine":                                           lang.text("Enter at least one folder for each selected machine.", "Для каждой выбранной машины укажите хотя бы одну папку."),
		"selected machine does not enforce folder limits":                                                              lang.text("The selected machine does not support folder-level restrictions.", "Выбранная машина не поддерживает ограничения по папкам."),
		"selected machines do not expose the requested tools":                                                          lang.text("The selected machines do not have the requested tools.", "На выбранных машинах нет запрошенных инструментов."),
		"file transfer requires canonical absolute folder paths below the filesystem root":                             lang.text("To transfer files, enter absolute folder paths, for example /srv/project.", "Для передачи файлов указывайте абсолютные пути папок, например /srv/project."),
		"specify at least one folder for each selected file transfer action":                                           lang.text("Enter at least one folder for each selected action.", "Для каждого выбранного действия укажите хотя бы одну папку."),
		"choose an existing bounded profile that can be delegated":                                                     lang.text("Select an existing profile that can be delegated.", "Выберите существующий профиль, который можно передавать."),
		"operation history unavailable; no change applied":                                                             lang.text("The operation log is unavailable. Permissions were not changed. Try again later.", "Журнал операций недоступен, права не изменены. Повторите позже."),
		"unknown file access level":                                                                                    lang.text("Unknown file access level.", "Неизвестный уровень доступа к файлам."),
		"folders need a file access level":                                                                             lang.text("Choose a file access level for the folders.", "Для папок выберите уровень доступа к файлам."),
		"commands need file editing and all files":                                                                     lang.text("Running commands requires read and edit access to all accessible files. Folder restrictions do not limit commands.", "Для запуска команд нужны «читать и изменять» и «все файлы»: папки не ограничивают команды."),
		"folders must be canonical absolute paths below the filesystem root":                                           lang.text("Use absolute folder paths without “..” or extra slashes, for example /srv/project.", "Папки — абсолютные пути без «..» и лишних слэшей, например /srv/project."),
		"a selected machine is no longer verified":                                                                     lang.text("One of the machines is no longer approved. Refresh this page.", "Одна из машин больше не подтверждена. Обновите страницу."),
		"a selected machine does not enforce folder limits":                                                            lang.text("One of the machines does not support folder-level restrictions.", "Одна из машин не поддерживает ограничение по папкам."),
		"enter at least one folder for a folder limit":                                                                 lang.text("Enter at least one folder.", "Укажите хотя бы одну папку."),
		"select at least one machine or the new machines":                                                              lang.text("Select at least one machine or include new machines in the fleet.", "Выберите хотя бы одну машину или включите новые машины флота."),
		"previous OAuth grants could not be safely replaced; no consent change applied":                                lang.text("Could not replace the connection’s previous keys. Try connecting again.", "Не удалось заменить прежние ключи подключения. Повторите подключение."),
	} {
		if err.Error() == text {
			return russian
		}
	}
	if errors.Is(err, errOAuthReconnectChanged) {
		return restart
	}
	return lang.text("Could not confirm the connection. Start the connection again.", "Не удалось подтвердить подключение. Начните подключение заново.")
}

// OAuth clients continue to receive the same status, codes, and descriptions.
// The authorize page has a separate, readable response for browser navigation.
func writeOAuthAuthorizeResponse(w http.ResponseWriter, r *http.Request, status int, payload map[string]any) {
	if !wantsHTML(r) {
		writeOAuthJSON(w, oauthDiagnosticAuthorize, status, payload)
		return
	}
	diagnoseOAuthResponse(oauthDiagnosticAuthorize, status, payload)
	english, russian := oauthAuthorizeErrorText(status, firstString(payload, "error"), firstString(payload, "error_description"))
	writeBrowserError(w, r, status, english, russian)
}

func oauthAuthorizeErrorText(status int, code, description string) (string, string) {
	switch description {
	case "invalid redirect_uri or resource":
		return "The callback or resource address is not allowed.", "Адрес возврата или ресурса не разрешён."
	case "redirect_uri is not registered for client":
		return "The callback address isn’t registered for this application.", "Адрес возврата не зарегистрирован для этого приложения."
	case "invalid PKCE parameters":
		return "The application sent invalid OAuth verification parameters.", "Приложение передало неверные параметры проверки OAuth."
	case "connection does not belong to this registration":
		return "This connection doesn’t belong to the application’s registration.", "Это подключение не относится к регистрации приложения."
	case "invalid password":
		return "Incorrect password.", "Неверный пароль."
	case "reconnect choice expired, already used, or busy":
		return "This confirmation expired, was already used, or is in progress. Start the connection again.", "Срок подтверждения истёк, оно уже использовано или ещё выполняется. Начните подключение заново."
	case "request origin is not allowed":
		return "The hub rejected the request from this address.", "Хаб отклонил запрос с этого адреса."
	}
	switch code {
	case "invalid_client":
		return "OAuth registration not found. Restore the verified registration or register again from the application.", "Регистрация OAuth не найдена. Восстановите проверенную регистрацию или зарегистрируйте приложение заново."
	case "invalid_request":
		return "The OAuth request is invalid.", "Неверный запрос OAuth."
	}
	switch status {
	case http.StatusMethodNotAllowed:
		return "This request method is not allowed.", "Этот метод запроса не поддерживается."
	case http.StatusUnauthorized, http.StatusForbidden:
		return "The hub did not authorize this connection.", "Хаб не разрешил это подключение."
	case http.StatusTooManyRequests:
		return "Too many requests. Try again later.", "Слишком много запросов. Повторите позже."
	default:
		return "The hub could not complete the authorization request.", "Хаб не смог завершить авторизацию."
	}
}
