package hub

import (
	"html/template"
	"net/http"
	"net/url"
)

func (s *Server) renderRegistrationRecovery(w http.ResponseWriter, r *http.Request, q url.Values, resource string) {
	w.Header().Set("X-Frame-Options", "DENY")
	if !s.authenticatedAdminCookie(r) {
		login := r.Clone(r.Context())
		login.URL.RawQuery = url.Values{"next": {"/oauth/authorize?" + q.Encode()}}.Encode()
		s.renderAdminLogin(w, login, "")
		return
	}
	loc := requestBrowserLanguage(r)
	loc.setHeaders(w)
	id, callback := q.Get("client_id"), q.Get("redirect_uri")
	host := loc.text("unknown", "не определён")
	if u, err := url.Parse(callback); err == nil && u.Hostname() != "" {
		host = u.Hostname()
	}
	releaseAuthAdmission(r)
	eligible := s.allowedResource(resource, r) && (s.allowedRedirect(callback) || isHTTPSOAuthRedirect(callback)) &&
		(!s.effectiveBearerSecurityProfile().RequirePKCE || validPKCEParameters(q.Get("code_challenge"), q.Get("code_challenge_method"), callback)) &&
		s.checkOriginalRegistration(id, callback, false) == nil
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; connect-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
	registrationRecoveryPage.Execute(w, struct {
		Language               browserLanguage
		Client, Callback, Host string
		Eligible               bool
	}{loc, id, callback, host, eligible})
}

var registrationRecoveryPage = template.Must(template.New("registration").Funcs(template.FuncMap{"copy": browserLanguage.text}).Parse(`<!doctype html>
<html lang="{{.Language}}"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{copy .Language "OAuth registration · BezHands" "Регистрация OAuth · BezHands"}}</title>
<style>body{color-scheme:light dark;background:Canvas;color:CanvasText;font:17px/1.5 system-ui;margin:8vh auto;padding:1rem;max-width:38rem;overflow-wrap:anywhere}code,strong{display:block;white-space:pre-wrap;direction:ltr;unicode-bidi:isolate}button{font:inherit;padding:.6em;margin:.3em 0;cursor:pointer}</style>
<main><h1>{{copy .Language "OAuth registration not found" "Регистрация OAuth не найдена"}}</h1>
<p>{{copy .Language "Public client ID" "Публичный ID клиента"}}<code id="client">{{.Client}}</code></p>
<p>{{copy .Language "Redirect URL" "Адрес возврата"}}<code id="callback">{{.Callback}}</code></p>
<p>{{copy .Language "Redirect host" "Хост возврата"}}<strong id="hostname">{{.Host}}</strong></p>
{{if .Eligible}}<p>{{copy .Language "The client ID and redirect URL exactly match an active archived registration. This does not verify the identity of the application. Check the redirect host before continuing." "ID и адрес возврата точно совпадают с действующей записью в архиве. Это не подтверждает личность приложения. Проверьте хост перед продолжением."}}</p>
<p>{{copy .Language "Restoring brings back the original registration. You’ll approve its permissions separately." "Восстановление вернёт исходную регистрацию. Права вы подтвердите отдельно."}}</p>
<button id="restore">{{copy .Language "Restore original registration" "Восстановить исходную регистрацию"}}</button>
{{else}}<p>{{copy .Language "The request could not be verified, so it cannot be restored. Start a new registration in the client application." "Данные запроса не проверены. Восстановление недоступно. Начните новую регистрацию в приложении-клиенте."}}</p>{{end}}
<button id="cancel">{{copy .Language "Cancel" "Отмена"}}</button><p role="alert"></p></main>
<script>
const main=document.querySelector('main'), restore=document.querySelector('#restore'), cancel=document.querySelector('#cancel');
cancel.onclick=()=>{main.textContent='{{copy .Language "Connection canceled. You may close this tab." "Подключение отменено. Можно закрыть вкладку."}}'};
if(restore) restore.onclick=async()=>{
 restore.disabled=cancel.disabled=true;
 try {
  const result=await fetch('/admin/api/oauth/recover-registration',{method:'POST',mode:'same-origin',redirect:'error',headers:{'Content-Type':'application/json'},body:JSON.stringify({client_id:document.querySelector('#client').textContent,redirect_uri:document.querySelector('#callback').textContent})});
  if(result.ok && (await result.json()).ok===true){location.reload();return}
 } catch {}
 cancel.disabled=false;
 document.querySelector('[role=alert]').textContent='{{copy .Language "The restore could not be confirmed. Reload the page to check again." "Не удалось подтвердить восстановление. Обновите страницу для повторной проверки."}}';
};
</script></html>`))
