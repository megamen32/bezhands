package hub

import (
	"html"
	"io"
	"net/http"
	"strings"
)

// adminLoginStyle repeats the colours of the panel this page leads to.
const adminLoginStyle = `*{box-sizing:border-box}body{margin:0;min-height:100vh;display:grid;place-items:center;background:#f5f5f7;color:#1d1d1f;font-family:-apple-system,"SF Pro Text",Inter,system-ui,sans-serif}.card{width:min(400px,calc(100vw - 32px));padding:32px;border-radius:18px;background:#fff}h1{margin:0 0 24px;font-size:28px;letter-spacing:-.02em}.err{margin:0 0 16px;padding:12px 14px;border-radius:12px;background:#fff0ee;color:#a1101f;font-size:14px}label{display:block;margin:0 0 8px;color:#3a3a3c;font-size:14px}input,button{width:100%;min-height:46px;padding:11px 14px;font:inherit;font-size:16px}input{margin-bottom:14px;border:1px solid #d2d2d7;border-radius:12px;background:#fff;color:#1d1d1f}input:focus{outline:3px solid #0071e355;border-color:#0071e3}button{border:0;border-radius:24px;background:#0071e3;color:#fff;font-weight:600;cursor:pointer}button:hover{background:#0066cc}.foot{margin:18px 0 0;color:#6e6e73;font-size:13px}a{color:#0066cc}`

// adminAppLinks make the panel an app on the home screen, from this page too.
const adminAppLinks = `<meta name="apple-mobile-web-app-capable" content="yes"><meta name="apple-mobile-web-app-title" content="BezHands"><link rel="manifest" href="/admin/root/app.webmanifest"><link rel="apple-touch-icon" href="/admin/root/icon-180.png"><link rel="icon" href="/admin/root/icon-192.png">`

// The button stays hidden where the browser has no passkeys.
func adminPasskeyLogin(text func(string) string) string {
	return `<div id="passkey" hidden><button id="passkey-login" type="button" data-rejected="` + text("login.passkey-rejected") + `" data-cancelled="` + text("login.passkey-cancelled") + `">` + text("login.passkey") + `</button><p id="passkey-status" class="foot" role="status"></p><p class="foot">` + text("login.or-password") + `</p></div><script>
(function () {
  const button = document.getElementById('passkey-login');
  const status = document.getElementById('passkey-status');
  if (!window.PublicKeyCredential) return;
  document.getElementById('passkey').hidden = false;
  const decode = (value) => Uint8Array.from(atob(value.replace(/-/g, '+').replace(/_/g, '/')), (char) => char.charCodeAt(0));
  const encode = (value) => btoa(Array.from(new Uint8Array(value), (byte) => String.fromCharCode(byte)).join('')).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  const send = async (step, body) => {
    const answer = await fetch('/admin/root/' + step, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
    if (!answer.ok) throw new Error(button.dataset.rejected);
    return answer.json();
  };
  button.addEventListener('click', async () => {
    button.disabled = true;
    status.textContent = '';
    try {
      const decision = { op: 'login' };
      const options = (await send('begin', decision)).publicKey;
      const allowCredentials = (options.allowCredentials || []).map((item) => ({ ...item, id: decode(item.id) }));
      const key = await navigator.credentials.get({ publicKey: { ...options, challenge: decode(options.challenge), allowCredentials } });
      const { clientDataJSON, authenticatorData, signature, userHandle } = key.response;
      await send('finish', { decision, assertion: { id: key.id, rawId: encode(key.rawId), type: key.type, response: { clientDataJSON: encode(clientDataJSON), authenticatorData: encode(authenticatorData), signature: encode(signature), userHandle: userHandle ? encode(userHandle) : null } } });
      const next = document.querySelector('#login-form [name=next]').value;
      if (next === location.pathname) location.reload(); else location.replace(next);
    } catch (error) {
      status.textContent = error.name === 'NotAllowedError' ? button.dataset.cancelled : error.message;
      button.disabled = false;
    }
  });
}());
</script>`
}

func (s *Server) renderAdminLogin(w http.ResponseWriter, r *http.Request, errorKey string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; connect-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; form-action 'self'; base-uri 'none'; img-src 'self'; manifest-src 'self'")
	next := safeAdminNext(r.URL.Query().Get("next"))
	if r.Method == http.MethodPost && strings.HasPrefix(r.PostForm.Get("next"), "/oauth/authorize?") {
		next = safeAdminNext(r.PostForm.Get("next"))
	}
	if next == "/admin/login" || next == "/admin/logout" {
		next = "/admin/"
	}
	lang := panelRequestLanguage(r)
	text := func(key string) string { return html.EscapeString(panelText(lang, key)) }
	errHTML := ""
	if errorKey != "" {
		errHTML = `<div class="err" role="alert">` + text(errorKey) + `</div>`
	}
	// A passkey opens root on every machine, so it opens the panel by itself.
	passkeyHTML, mfaHTML, passkey := "", "", s.webAuthnEnrolled()
	if passkey {
		passkeyHTML = adminPasskeyLogin(text)
	}
	if s.securityRequiresMFA() {
		required := " required"
		if passkey {
			required = ""
		}
		mfaHTML = `<label for="mfa_code">` + text("login.mfa") + `</label><input id="mfa_code" name="mfa_code" inputmode="numeric" autocomplete="one-time-code" pattern="[0-9]{6}"` + required + `>`
	}
	page := `<!doctype html><html lang="` + lang + `"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>` + text("login.title") + `</title>` + adminAppLinks + `<style>` + adminLoginStyle + `</style></head><body><main class="card"><h1>BezHands</h1>` + panelLoginLanguagePicker(lang, text) + errHTML + passkeyHTML +
		`<form id="login-form" method="post" action="/admin/login"><input type="hidden" name="next" value="` + html.EscapeString(next) + `"><label for="password">` + text("login.password") + `</label><input id="password" name="password" type="password" autocomplete="current-password" autofocus required>` + mfaHTML +
		`<button type="submit">` + text("login.sign-in") + `</button></form><p class="foot">` + text("login.help") + ` <a href="https://became.bezrabotnyi.com/#/docs/CONFIGURATION" target="_blank" rel="noopener">` + text("login.find-password") + `</a></p></main></body></html>`
	_, _ = io.WriteString(w, page)
}

func panelLoginLanguagePicker(lang string, text func(string) string) string {
	option := func(value string) string {
		selected := ""
		if lang == value {
			selected = " selected"
		}
		return `<option value="` + value + `"` + selected + `>` + text("language."+value) + `</option>`
	}
	return `<label for="panel-language">` + text("language.label") + `</label><select id="panel-language">` +
		option("en") + option("ru") + `</select><script>
document.getElementById('panel-language').addEventListener('change', (event) => {
  const language = event.currentTarget.value;
  if (language !== 'en' && language !== 'ru') return;
  document.cookie = '` + panelLanguageCookie + `=' + language + '; Path=/admin; Max-Age=31536000; SameSite=Lax' +
    (location.protocol === 'https:' ? '; Secure' : '');
  // Navigate with GET, never resubmit a password after changing language.
  const next = document.querySelector('#login-form input[name=next]').value;
  location.replace('/admin/login?' + new URLSearchParams({ next }));
});
</script>`
}
