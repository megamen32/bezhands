package hub

import (
	"html"
	"io"
	"net/http"
	"strings"
)

// adminLoginStyle repeats the colours of the panel this page leads to.
const adminLoginStyle = `*{box-sizing:border-box}body{margin:0;min-height:100vh;display:grid;place-items:center;background:#f5f5f7;color:#1d1d1f;font-family:-apple-system,"SF Pro Text",Inter,system-ui,sans-serif}.card{width:min(400px,calc(100vw - 32px));padding:32px;border-radius:18px;background:#fff}h1{margin:0 0 24px;font-size:28px;letter-spacing:-.02em}.err{margin:0 0 16px;padding:12px 14px;border-radius:12px;background:#fff0ee;color:#a1101f;font-size:14px}label{display:block;margin:0 0 8px;color:#3a3a3c;font-size:14px}input,button{width:100%;min-height:46px;padding:11px 14px;font:inherit;font-size:16px}input{margin-bottom:14px;border:1px solid #d2d2d7;border-radius:12px;background:#fff;color:#1d1d1f}input:focus{outline:3px solid #0071e355;border-color:#0071e3}button{border:0;border-radius:24px;background:#0071e3;color:#fff;font-weight:600;cursor:pointer}button:hover{background:#0066cc}#webauthn-login{margin-bottom:10px;background:#f0f0f2;color:#1d1d1f}.foot{margin:18px 0 0;color:#6e6e73;font-size:13px}a{color:#0066cc}`

func (s *Server) renderAdminLogin(w http.ResponseWriter, r *http.Request, errMsg string) {
	lang := browserPageLanguage(w, r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; connect-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; form-action 'self'; base-uri 'none'")
	next := safeAdminNext(r.URL.Query().Get("next"))
	if r.Method == http.MethodPost && strings.HasPrefix(r.PostForm.Get("next"), "/oauth/authorize?") {
		next = safeAdminNext(r.PostForm.Get("next"))
	}
	if next == "/admin/login" || next == "/admin/logout" {
		next = "/admin/"
	}
	errHTML := ""
	if errMsg != "" {
		errHTML = `<div class="err">` + html.EscapeString(errMsg) + `</div>`
	}
	mfaHTML := ""
	if s.securityRequiresMFA() {
		passkeyEnrolled := s.webAuthnEnrolled()
		mfaRequired := " required"
		if passkeyEnrolled {
			mfaRequired = ""
		}
		mfaHTML = `<label for="mfa_code">` + lang.text("MFA code", "MFA-код") + `</label><input id="mfa_code" name="mfa_code" inputmode="numeric" autocomplete="one-time-code" pattern="[0-9]{6}"` + mfaRequired + `>`
		if passkeyEnrolled {
			mfaHTML += `<button id="webauthn-login" type="button">` + lang.text("Sign in with a passkey", "Войти с passkey") + `</button><div id="webauthn-status" class="foot" role="status" aria-live="polite"></div><script>
(function () {
  const form = document.getElementById('login-form');
  const button = document.getElementById('webauthn-login');
  const status = document.getElementById('webauthn-status');
  const decode = (value) => Uint8Array.from(atob(value.replace(/-/g, '+').replace(/_/g, '/') + '='.repeat((4 - value.length % 4) % 4)), (char) => char.charCodeAt(0));
  const encode = (value) => { let binary = ''; new Uint8Array(value).forEach((byte) => { binary += String.fromCharCode(byte); }); return btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/g, ''); };
  const fail = (error) => { status.textContent = error instanceof Error ? error.message : '` + lang.text("Passkey verification failed", "Passkey не подтверждён") + `'; button.disabled = false; };
  button.addEventListener('click', async () => {
    button.disabled = true;
    status.textContent = '` + lang.text("Confirm your passkey in the browser", "Подтвердите passkey в браузере") + `';
    try {
      if (!window.PublicKeyCredential || !navigator.credentials) throw new Error('` + lang.text("This browser does not support passkeys", "Этот браузер не поддерживает passkey") + `');
      const begin = await fetch('/admin/api/security/mfa/webauthn/login/begin', { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: '{}' });
      if (!begin.ok) throw new Error('` + lang.text("Could not start passkey verification", "Не удалось начать проверку passkey") + `');
      const options = (await begin.json()).publicKey;
      options.challenge = decode(options.challenge);
      if (options.allowCredentials) options.allowCredentials = options.allowCredentials.map((item) => ({ ...item, id: decode(item.id) }));
      const credential = await navigator.credentials.get({ publicKey: options });
      if (!credential) throw new Error('` + lang.text("No passkey selected", "Passkey не выбран") + `');
      const response = credential.response;
      const finish = await fetch('/admin/api/security/mfa/webauthn/login/finish', { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ id: credential.id, rawId: encode(credential.rawId), response: { clientDataJSON: encode(response.clientDataJSON), authenticatorData: encode(response.authenticatorData), signature: encode(response.signature), userHandle: response.userHandle ? encode(response.userHandle) : null }, type: credential.type }) });
      if (!finish.ok) throw new Error('` + lang.text("The hub rejected the passkey", "Сервер отклонил passkey") + `');
      document.getElementById('mfa_code').required = false;
      form.submit();
    } catch (error) { fail(error); }
  });
}());
</script>`
		}
	}
	page := `<!doctype html><html ` + `lang="` + string(lang) + `"` + `><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>` + lang.text("Sign in to BezHands", "Вход в BezHands") + `</title><style>` + adminLoginStyle + `</style></head><body><main class="card"><h1>BezHands</h1>` + errHTML +
		`<form id="login-form" method="post" action="/admin/login"><input type="hidden" name="next" value="` + html.EscapeString(next) + `"><label for="password">` + lang.text("Administrator password", "Пароль администратора") + `</label><input id="password" name="password" type="password" autocomplete="current-password" autofocus required>` + mfaHTML +
		`<button type="submit">` + lang.text("Sign in", "Войти") + `</button></form><p class="foot">` + lang.text("The password was set during installation. If someone else installed BezHands, ask them for it. There is no default password.", "Пароль задан при установке. Если BezHands устанавливали не вы, спросите того, кто это делал. Пароля по умолчанию нет.") + ` <a href="https://became.bezrabotnyi.com/#/docs/CONFIGURATION" target="_blank" rel="noopener">` + lang.text("Where to find it", "Где его найти") + `</a></p></main></body></html>`
	_, _ = io.WriteString(w, page)
}
