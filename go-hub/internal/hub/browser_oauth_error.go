package hub

import (
	"fmt"
	"html"
	"net/http"
)

func writeOAuthAuthorizeError(w http.ResponseWriter, r *http.Request, status int, fields map[string]any) {
	w.Header().Add("Vary", "Accept")
	if !wantsHTML(r) {
		writeOAuthJSON(w, oauthDiagnosticAuthorize, status, fields)
		return
	}
	logOAuthResponse(oauthDiagnosticAuthorize, status, fields)
	loc := requestBrowserLanguage(r)
	loc.setHeaders(w)
	setOAuthConsentHeaders(w)
	title := loc.text("Could not connect to BezHands", "Не удалось подключиться к BezHands")
	message := oauthBrowserError(loc, firstString(fields, "error_description", "error", "detail"))
	w.WriteHeader(status)
	_, _ = fmt.Fprint(w, `<!doctype html><html lang="`, loc, `"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>`, html.EscapeString(title), `</title><main><h1>`, html.EscapeString(title), `</h1><p>`, html.EscapeString(message), `</p></main></html>`)
}

func oauthBrowserError(loc browserLanguage, reason string) string {
	switch reason {
	case "invalid password":
		return loc.text("Incorrect password.", "Неверный пароль.")
	case "invalid redirect_uri or resource", "redirect_uri is not registered for client":
		return loc.text("The redirect URL or resource is not allowed for this application.", "Приложению не разрешено использовать этот адрес возврата или ресурс.")
	case "connection does not belong to this registration":
		return loc.text("This connection does not belong to the application’s registration.", "Это подключение не относится к регистрации приложения.")
	case "invalid PKCE parameters":
		return loc.text("The application sent invalid PKCE parameters.", "Приложение передало неверные параметры PKCE.")
	case "invalid_client", "OAuth registration is missing; restore its verified registration or register again":
		return loc.text("The OAuth registration was not found. Restore the verified registration or register again.", "Регистрация OAuth не найдена. Восстановите проверенную регистрацию или зарегистрируйте приложение заново.")
	case "access_denied", "request origin is not allowed":
		return loc.text("This application was not allowed to connect. Start a new connection from the application.", "Приложению не разрешено подключение. Начните подключение заново в приложении.")
	default:
		return loc.text("Return to the application and start a new connection.", "Вернитесь в приложение и начните подключение заново.")
	}
}
