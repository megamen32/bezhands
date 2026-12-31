package hub

// connectGuidePage leads a person through connecting an AI to this Hub. The
// choice of AI works without JavaScript; the script only copies values.
var connectGuidePage = bilingualBrowserTemplate("connect", func(lang browserLocale) string {
	return `<!doctype html>
<html ` + `lang="` + string(lang) + `"` + `><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>` + lang.text("Connect an AI to BezHands", "Подключить ИИ к BezHands") + `</title>
<style>
:root{color:#1d1d1f;background:#f5f5f7;font-family:-apple-system,"SF Pro Text",Inter,system-ui,sans-serif}
*{box-sizing:border-box}body{margin:0;background:#f5f5f7}
main{max-width:760px;margin:0 auto;padding:32px 16px 48px}
h1{font-size:28px;margin:0 0 8px}h2{font-size:20px;margin:0 0 12px}h3{font-size:16px;margin:18px 0 8px}
p,li{line-height:1.5}.muted{color:#6e6e73}
.card{background:#fff;border:1px solid #d2d2d7;border-radius:12px;padding:20px;margin:16px 0}
.warn{border-color:#d70015;background:#fff5f5}
.picks{display:grid;grid-template-columns:repeat(auto-fit,minmax(180px,1fr));gap:10px}
.picks label{display:block;border:1px solid #d2d2d7;border-radius:12px;padding:14px;cursor:pointer;background:#fff}
.picks label b{display:block;font-size:16px;white-space:nowrap}.picks label span{color:#6e6e73;font-size:14px}
.pick{position:absolute;opacity:0;pointer-events:none}
#pick-chatgpt:checked~.choose label[for=pick-chatgpt],#pick-claude:checked~.choose label[for=pick-claude],#pick-program:checked~.choose label[for=pick-program]{border-color:#0071e3;box-shadow:0 0 0 2px #0071e3 inset}
.pick:focus-visible~.choose label{outline:none}
.ai,.after{display:none}
#pick-chatgpt:checked~[data-ai=chatgpt],#pick-claude:checked~[data-ai=claude],#pick-program:checked~[data-ai=program],.pick:checked~.after{display:block}
ol{padding-left:22px}ol>li{margin:12px 0}
.value{border:1px solid #d2d2d7;border-radius:10px;background:#f5f5f7;padding:10px 12px;margin:8px 0}
.value .field{display:block;font-size:13px;color:#6e6e73;margin-bottom:4px}
.value code{display:block;font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;font-size:14px;white-space:pre-wrap;word-break:normal;overflow-wrap:normal;overflow-x:auto}
code{font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;font-size:14px;background:#f0f0f2;border-radius:6px;padding:1px 5px;white-space:nowrap}
.value code{background:none;padding:0}
button.copy{margin-top:8px;min-height:36px;padding:6px 14px;border:0;border-radius:8px;background:#0071e3;color:#fff;font:inherit;font-size:14px;cursor:pointer}
a{color:#0071e3}a.go{display:inline-block;margin:6px 0;font-weight:600}
details{margin-top:8px}summary{cursor:pointer;font-weight:600}
.program details{border:1px solid #d2d2d7;border-radius:10px;padding:10px 12px;margin:8px 0}.program details ol{margin:8px 0 0}
@media (max-width:520px){main{padding:12px 12px 40px}h1{font-size:22px}.card{padding:14px;margin:10px 0}.picks{grid-template-columns:1fr;gap:8px}.picks label{padding:10px 12px}}
</style></head><body><main>
<h1>` + lang.text("Connect your AI to BezHands", "Подключите свой ИИ к BezHands") + `</h1>
<p>` + lang.text("The hub is the BezHands installation on your server. It lets your AI see and work with your computers.", "Хаб — это BezHands на вашем сервере: через него ИИ видит ваши компьютеры и работает на них.") + `</p>
<p class="muted">` + lang.text("Your hub address:", "Адрес вашего хаба:") + ` <code>{{.Origin}}</code> ` + lang.text("— your AI uses this address to find the hub. The values you need are below. Click Copy and paste each one into the field with the same name.", "— по этому адресу ИИ находит ваш хаб. Всё, что нужно вставить, уже подставлено ниже: нажмите «Скопировать» и вставьте в поле с тем же названием.") + `</p>
{{if .Missing}}<section class="card warn" data-reach="missing"><h2>` + lang.text("You need a public HTTPS address first", "Сначала нужен публичный HTTPS-адрес") + `</h2>
<p>{{if eq .Reach "no_https"` + lang.text("}}The hub does not use HTTPS{{else}}The address", "}}Хаб открыт без HTTPS{{else}}Адрес") + ` <code>{{.Origin}}</code> ` + lang.text("is only reachable on your own network{{end}}. ChatGPT and Claude on the web run on their own servers and cannot use this address.", "виден только в вашей сети{{end}}. ChatGPT и Claude на сайте работают на своих серверах и до такого адреса не достучатся.") + `</p>
<p>` + lang.text("On the computer running the hub, run", "Что сделать: на компьютере с хабом выполните") + ` <code>sudo bezhands tunnel enable</code>` + lang.text(", then", ", потом") + ` <code>bezhands urls</code> ` + lang.text("and reopen this page using the address on the “public hub” line. Apps running on this computer, such as Claude Code or Codex, can use the current address.", "и откройте эту страницу по адресу из строки «public hub». Программа на этом же компьютере (Claude Code, Codex) подключится и по нынешнему адресу.") + `</p></section>{{end}}
<input class="pick" type="radio" name="ai" id="pick-chatgpt"><input class="pick" type="radio" name="ai" id="pick-claude"><input class="pick" type="radio" name="ai" id="pick-program">
<section class="card choose"><h2>` + lang.text("Which AI are you connecting?", "Какой ИИ подключаете?") + `</h2><div class="picks">
<label for="pick-chatgpt"><b>ChatGPT</b><span>` + lang.text("in your browser at chatgpt.com", "на сайте chatgpt.com в браузере") + `</span></label>
<label for="pick-claude"><b>Claude</b><span>` + lang.text("at claude.ai or in the app", "на сайте claude.ai или в приложении") + `</span></label>
<label for="pick-program"><b>` + lang.text("An app on your computer", "Программа на компьютере") + `</b><span>` + lang.text("Claude Code, Codex, OpenCode, and others", "Claude Code, Codex, OpenCode и другие") + `</span></label>
</div></section>
<section class="card ai" data-ai="chatgpt"><h2>ChatGPT</h2>
<p class="muted">` + lang.text("You’ll need ChatGPT Business, Enterprise, or Edu and chatgpt.com in a desktop browser. OpenAI supports custom MCP connections only on these plans and in the browser, not in the mobile app. On Business, a workspace administrator or owner adds the connection.", "Что нужно: ChatGPT Business, Enterprise или Edu и сайт chatgpt.com в браузере компьютера. Свои MCP-подключения OpenAI разрешает только на этих планах и только в браузере, не в приложении на телефоне. В Business подключение добавляет администратор или владелец рабочего пространства.") + ` <a href="https://help.openai.com/en/articles/12584461-connecting-custom-mcp-servers-in-chatgpt" target="_blank" rel="noopener">` + lang.text("OpenAI Help", "Справка OpenAI") + `</a></p>
<ol>
<li>` + lang.text("In ChatGPT, open Plugins, click “+”, and choose Add custom MCP server.", "В ChatGPT откройте страницу «Плагины» (Plugins), нажмите «+» и выберите «Добавить свой MCP-сервер» (Add custom MCP server).") + `<br><a class="go" href="https://chatgpt.com/" target="_blank" rel="noopener">` + lang.text("Open ChatGPT", "Открыть ChatGPT") + `</a><details><summary>` + lang.text("Don’t see Plugins? Turn on Developer mode", "Нет «Плагинов»? Включите «Режим разработчика»") + `</summary><p>` + lang.text("Go to Settings → Apps → Advanced settings, turn on Developer mode, and choose Create. Fill in the same fields below. The setting might not be available for your account or might be disabled by your workspace administrator. Use the same switch to turn it off.", "Настройки → «Приложения» → «Дополнительные настройки»: включите «Режим разработчика», затем «Создать» и те же поля ниже. Пункта может не быть: его не даёт ваш аккаунт или администратор рабочего пространства. Чтобы выключить, снимите тот же переключатель.") + `</p></details></li>
<li>` + lang.text("Fill in these fields:", "Заполните поля:") + `
<div class="value"><span class="field">` + lang.text("Name", "Поле «Название» (Name)") + `</span><code>BezHands</code><button class="copy" type="button" data-copy="BezHands">` + lang.text("Copy", "Скопировать") + `</button></div>
<div class="value"><span class="field">` + lang.text("Server URL", "Поле «URL сервера» (Server URL)") + `</span><code>{{.MCP}}</code><button class="copy" type="button" data-copy="{{.MCP}}">` + lang.text("Copy", "Скопировать") + `</button></div>
` + lang.text("Under Authentication, choose OAuth. Select “I understand and want to continue,” then click Create.", "В поле «Аутентификация» (Authentication) выберите OAuth. Подтвердите, что понимаете риск (I understand and want to continue), и нажмите «Создать» (Create).") + `</li>
<li>` + lang.text("The hub’s sign-in page opens. You don’t need a key. Enter the administrator password", "Откроется окно входа этого хаба. Ключ не нужен: введите пароль администратора") + ` <span class="muted">` + lang.text("(set during BezHands installation;", "(его задали при установке BezHands;") + ` <a href="#admin-password">` + lang.text("forgot it?", "не помните?") + `</a>)</span>` + lang.text(", choose an access level (see below), and confirm.", ", выберите уровень доступа (подсказка ниже) и подтвердите.") + `</li>
<li>` + lang.text("In a new chat, click “+” and enable BezHands.", "В новом чате нажмите «+» и включите BezHands.") + `</li>
</ol></section>
<section class="card ai" data-ai="claude"><h2>Claude</h2>
<ol>
<li>` + lang.text("Open Connectors in Claude’s settings.", "Откройте настройки Claude, раздел «Коннекторы».") + `<br><a class="go" href="https://claude.ai/settings/connectors" target="_blank" rel="noopener">` + lang.text("Open Claude Connectors", "Открыть коннекторы Claude") + `</a><br><span class="muted">` + lang.text("If the link doesn’t open, go to your profile menu → Settings (Customize in newer versions) → Connectors. On a team account, the organization owner adds the connector.", "Если ссылка не открылась: меню вашего профиля → «Настройки» (в новых версиях «Настроить») → «Коннекторы». В командном аккаунте коннектор добавляет владелец организации.") + `</span></li>
<li>` + lang.text("Click Add custom connector and fill in these fields:", "Нажмите «Добавить свой коннектор» (Add custom connector) и заполните поля:") + `
<div class="value"><span class="field">` + lang.text("Name", "Поле «Название» (Name)") + `</span><code>BezHands</code><button class="copy" type="button" data-copy="BezHands">` + lang.text("Copy", "Скопировать") + `</button></div>
<div class="value"><span class="field">` + lang.text("Remote MCP server URL", "Поле «URL удалённого MCP-сервера» (Remote MCP server URL)") + `</span><code>{{.MCP}}</code><button class="copy" type="button" data-copy="{{.MCP}}">` + lang.text("Copy", "Скопировать") + `</button></div>
` + lang.text("Leave the extra OAuth fields blank and click Add.", "Дополнительные настройки OAuth оставьте пустыми и нажмите «Добавить».") + `</li>
<li>` + lang.text("Click Connect. The hub’s sign-in page opens. You don’t need a key. Enter the administrator password", "Нажмите «Подключить» (Connect). Откроется окно входа этого хаба. Ключ не нужен: введите пароль администратора") + ` <span class="muted">` + lang.text("(set during BezHands installation;", "(его задали при установке BezHands;") + ` <a href="#admin-password">` + lang.text("forgot it?", "не помните?") + `</a>)</span>` + lang.text(", choose an access level (see below), and confirm.", ", выберите уровень доступа (подсказка ниже) и подтвердите.") + `</li>
<li>` + lang.text("In the chat, click “+” or the tools icon and enable BezHands.", "В чате нажмите «+» или значок инструментов и включите BezHands.") + `</li>
</ol></section>
<section class="card ai program" data-ai="program"><h2>` + lang.text("An app on your computer", "Программа на компьютере") + `</h2>
<p>` + lang.text("The app needs a connection token. The hub’s dashboard provides it with a command or configuration you can copy.", "Программе нужен токен подключения. Его выдаёт панель этого хаба, сразу вместе с готовой командой или настройками.") + `</p>
<ol>
<li>` + lang.text("Open the hub dashboard and sign in with the administrator password", "Откройте панель хаба и войдите с паролем администратора") + ` <span class="muted">` + lang.text("(set during BezHands installation;", "(его задали при установке BezHands;") + ` <a href="#admin-password">` + lang.text("forgot it?", "не помните?") + `</a>)</span>` + lang.text(". Select Connections in the sidebar.", ". Слева выберите раздел «Подключения».") + `<br><a class="go" href="{{.Connections}}" target="_blank" rel="noopener">` + lang.text("Open dashboard", "Открыть панель") + `</a></li>
<li>` + lang.text("Click “+ Add connection.” Enter a name, for example", "Нажмите «+ Добавить подключение», придумайте название (например,") + ` <code>noutbuk</code>` + lang.text(", choose an access level (see below), and click Issue token.", "), выберите уровень доступа (подсказка ниже) и нажмите «Выдать токен».") + `</li>
<li>` + lang.text("Then open your app:", "Дальше откройте свою программу:") + `</li>
</ol>
<details><summary>Claude Code</summary><ol>
<li>` + lang.text("In the dashboard’s app selector, leave Claude Code selected and click Copy.", "В панели в списке «Какую программу подключаете» оставьте Claude Code и нажмите «Скопировать».") + `</li>
<li>` + lang.text("Paste the command into your terminal and press Enter.", "Вставьте команду в терминал и нажмите Enter.") + `</li>
<li>` + lang.text("Restart Claude Code.", "Перезапустите Claude Code.") + `</li>
</ol></details>
<details><summary>Codex</summary><ol>
<li>` + lang.text("In the dashboard’s app selector, choose Codex and click Copy.", "В панели в списке «Какую программу подключаете» выберите Codex и нажмите «Скопировать».") + `</li>
<li>` + lang.text("Open", "Откройте файл") + ` <code>~/.codex/config.toml</code> ` + lang.text("(create the file if it doesn’t exist) and paste the text at the end.", "(нет файла — создайте) и вставьте текст в конец.") + `</li>
<li>` + lang.text("Save the file and restart Codex.", "Сохраните файл и перезапустите Codex.") + `</li>
</ol></details>
<details><summary>` + lang.text("Another app", "Другая программа") + `</summary><ol>
<li>` + lang.text("In the dashboard, select your app or Other and click Copy.", "В панели выберите свою программу или «Другая» и нажмите «Скопировать».") + `</li>
<li>` + lang.text("Paste the text into the app’s MCP settings, then restart it.", "Вставьте текст в настройки MCP этой программы и перезапустите её.") + `</li>
<li>` + lang.text("If the app asks for the address separately:", "Если программа спросит адрес отдельно:") + `<div class="value"><span class="field">` + lang.text("MCP URL", "Адрес MCP (URL)") + `</span><code>{{.MCP}}</code><button class="copy" type="button" data-copy="{{.MCP}}">` + lang.text("Copy", "Скопировать") + `</button></div></li>
</ol></details>
<p class="muted">` + lang.text("The copied text includes both the address and the token. Treat the token like a password: don’t post it or send it in a chat. If you closed the window without copying it, issue a new token.", "В скопированном тексте уже есть адрес и токен. Токен работает как пароль: не отправляйте его в чат и не публикуйте. Закрыли окно, не скопировав, — выдайте новый токен.") + `</p></section>
<section class="card after" id="admin-password"><h2>` + lang.text("Administrator password", "Пароль администратора") + `</h2>
<p>` + lang.text("The password was set during BezHands installation. There is no default password, and it isn’t shown on this page.", "Его задали при установке BezHands; пароля по умолчанию нет. Эта страница пароль не показывает.") + `</p>
<details id="admin-password-help"><summary>` + lang.text("Forgot your password?", "Не помните пароль?") + `</summary>
<p>` + lang.text("On the computer running the hub, the password is in its configuration file. For a system-wide installation:", "На компьютере, где установлен хаб, пароль записан в файле настроек. Установка для всей системы:") + `</p>
<div class="value"><code>sudo grep ADMIN_PASSWORD /etc/gptadmin/gptadmin.env</code><button class="copy" type="button" data-copy="sudo grep ADMIN_PASSWORD /etc/gptadmin/gptadmin.env">` + lang.text("Copy", "Скопировать") + `</button></div>
<p>` + lang.text("For a per-user installation:", "Установка для одного пользователя:") + `</p>
<div class="value"><code>grep ADMIN_PASSWORD ~/.config/gptadmin/gptadmin.env</code><button class="copy" type="button" data-copy="grep ADMIN_PASSWORD ~/.config/gptadmin/gptadmin.env">` + lang.text("Copy", "Скопировать") + `</button></div>
<p>` + lang.text("On Windows, the installer shows the path to the credentials file. If someone else installed BezHands, ask them for the password. Don’t share the entire configuration file: it contains other secrets.", "На Windows установщик показывает путь к файлу с учётными данными. Если BezHands ставили не вы, спросите пароль у того, кто ставил. Не пересылайте файл целиком: в нём есть и другие секреты.") + `</p></details></section>
<section class="card after"><h2>` + lang.text("Which access level should you choose?", "Какой уровень доступа выбрать") + `</h2>
<p>` + lang.text("Start with read-only access. The AI can see the machine list, status, and permitted files, but it can’t run commands or make changes. If you need it to make repairs, reconnect with permissions that allow the changes you want.", "Для начала выберите «Только чтение». ИИ сможет посмотреть список машин, их состояние и разрешённые файлы, но не сможет запускать команды или что-либо менять. Если понадобится что-то починить, подключите его заново с нужными для этого правами.") + `</p></section>
<section class="card after"><h2>` + lang.text("Check the connection", "Проверьте подключение") + `</h2>
<p>` + lang.text("Give your AI its first task:", "Напишите ИИ первое задание:") + `</p>
<div class="value"><code>` + lang.text("Show me which machines are connected to BezHands. Don’t change anything.", "Покажи, какие машины подключены к BezHands. Ничего не изменяй.") + `</code><button class="copy" type="button" data-copy="` + lang.text("Show me which machines are connected to BezHands. Don’t change anything.", "Покажи, какие машины подключены к BezHands. Ничего не изменяй.") + `">` + lang.text("Copy", "Скопировать") + `</button></div>
<p>` + lang.text("The AI should contact BezHands and list the machines by name, as shown under Machines and MCP in the dashboard. For a new hub with no machines, “no machines yet” means the AI reached the hub. If it says it can’t see BezHands, make sure BezHands is enabled in the chat and connect again.", "Правильный ответ: ИИ обращается к BezHands и перечисляет машины по именам, как в панели в разделе «Машины и MCP». На новом хабе, где машин ещё нет, правильный ответ — «машин пока нет»: ИИ до хаба достучался. Если ИИ отвечает, что не видит BezHands, проверьте, что BezHands включён в этом чате, и подключите заново.") + `</p>
<p>` + lang.text("If a server stops responding, ask the AI to investigate and report back:", "Если сервер перестал отвечать — ИИ только посмотрит и расскажет:") + `</p>
<div class="value"><code>` + lang.text("My server stopped responding. Find out why. Don’t change or restart anything.", "Мой сервер перестал отвечать. Посмотри, что с ним, и найди причину. Ничего не изменяй и не перезапускай.") + `</code><button class="copy" type="button" data-copy="` + lang.text("My server stopped responding. Find out why. Don’t change or restart anything.", "Мой сервер перестал отвечать. Посмотри, что с ним, и найди причину. Ничего не изменяй и не перезапускай.") + `">` + lang.text("Copy", "Скопировать") + `</button></div>
<p class="muted">` + lang.text("If the hub itself isn’t responding, the AI can’t reach the machines. Make sure the computer running the hub is on and connected to the network.", "Если не отвечает сам хаб, ИИ до машин не достучится: проверьте, что компьютер с хабом включён и в сети.") + `</p>
<p>` + lang.text("For example, if a website goes down:", "Пример настоящей задачи, когда сломался сайт:") + `</p>
<div class="value"><code>` + lang.text("I can’t open my site, example.com. Find out why without changing anything.", "Мой сайт example.com не открывается. Найди причину, ничего не изменяй.") + `</code><button class="copy" type="button" data-copy="` + lang.text("I can’t open my site, example.com. Find out why without changing anything.", "Мой сайт example.com не открывается. Найди причину, ничего не изменяй.") + `">` + lang.text("Copy", "Скопировать") + `</button></div>
<p class="muted">` + lang.text("Replace example.com with your website’s address. The AI checks services and logs on the machines and reports what it finds.", "Вместо example.com напишите адрес своего сайта. ИИ посмотрит службы и журналы на машинах и расскажет, что нашёл.") + `</p></section>
<section class="card"><details><summary>` + lang.text("For developers", "Для разработчиков") + `</summary>
<p>` + lang.text("The connection uses MCP (Streamable HTTP) and OAuth 2.1 (Authorization Code + PKCE). The same information is available in machine-readable form:", "Подключение по MCP (Streamable HTTP) с OAuth 2.1 (Authorization Code + PKCE). Те же данные для программ:") + ` <a href="{{.Manifest}}">{{.Manifest}}</a>.</p>
<ul><li>MCP: <code>{{.MCP}}</code></li>
<li>OAuth: <a href="{{.OAuthMeta}}">{{.OAuthMeta}}</a></li>
<li>` + lang.text("Actions schema for Custom GPTs:", "Схема действий для Custom GPT:") + ` <a href="{{.OpenAPI}}">{{.OpenAPI}}</a></li></ul></details></section>
</main>
<script>
var openPasswordHelp = function () {
  if (location.hash !== '#admin-password') return;
  var help = document.getElementById('admin-password-help');
  if (help) help.open = true;
};
window.addEventListener('hashchange', openPasswordHelp);
openPasswordHelp();
document.addEventListener('click', function (event) {
  if (event.target.closest('a[href="#admin-password"]')) { var help = document.getElementById('admin-password-help'); if (help) help.open = true; return; }
  var button = event.target.closest('button.copy');
  if (!button) return;
  var text = button.getAttribute('data-copy');
  var done = function () { button.textContent = '` + lang.text("Copied", "Скопировано") + `'; setTimeout(function () { button.textContent = '` + lang.text("Copy", "Скопировать") + `'; }, 1500); };
  var fallback = function () {
    var area = document.createElement('textarea');
    area.value = text; area.setAttribute('readonly', ''); area.style.position = 'fixed'; area.style.opacity = '0';
    document.body.appendChild(area); area.select();
    try { document.execCommand('copy'); done(); } finally { document.body.removeChild(area); }
  };
  if (navigator.clipboard && window.isSecureContext) navigator.clipboard.writeText(text).then(done, fallback); else fallback();
});
</script>
</body></html>
`
})
