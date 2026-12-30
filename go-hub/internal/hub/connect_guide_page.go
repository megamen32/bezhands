package hub

import "html/template"

// connectGuidePage leads a person through connecting an AI to this Hub. The
// choice of AI works without JavaScript; the script only copies values.
var connectGuidePage = template.Must(template.New("connect").Parse(`<!doctype html>
<html lang="ru"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Подключить ИИ к BezHands</title>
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
<h1>Подключите свой ИИ к BezHands</h1>
<p>Хаб — это BezHands на вашем сервере: через него ИИ видит ваши компьютеры и работает на них.</p>
<p class="muted">Адрес вашего хаба: <code>{{.Origin}}</code> — по этому адресу ИИ находит ваш хаб. Всё, что нужно вставить, уже подставлено ниже: нажмите «Скопировать» и вставьте в поле с тем же названием.</p>
{{if .Missing}}<section class="card warn" data-reach="missing"><h2>Сначала нужен публичный HTTPS-адрес</h2>
<p>{{if eq .Reach "no_https"}}Хаб открыт без HTTPS{{else}}Адрес <code>{{.Origin}}</code> виден только в вашей сети{{end}}. ChatGPT и Claude на сайте работают на своих серверах и до такого адреса не достучатся.</p>
<p>Что сделать: на компьютере с хабом выполните <code>sudo bezhands tunnel enable</code>, потом <code>bezhands urls</code> и откройте эту страницу по адресу из строки «public hub». Программа на этом же компьютере (Claude Code, Codex) подключится и по нынешнему адресу.</p></section>{{end}}
<input class="pick" type="radio" name="ai" id="pick-chatgpt"><input class="pick" type="radio" name="ai" id="pick-claude"><input class="pick" type="radio" name="ai" id="pick-program">
<section class="card choose"><h2>Какой ИИ подключаете?</h2><div class="picks">
<label for="pick-chatgpt"><b>ChatGPT</b><span>на сайте chatgpt.com в браузере</span></label>
<label for="pick-claude"><b>Claude</b><span>на сайте claude.ai или в приложении</span></label>
<label for="pick-program"><b>Программа на компьютере</b><span>Claude Code, Codex, OpenCode и другие</span></label>
</div></section>
<section class="card ai" data-ai="chatgpt"><h2>ChatGPT</h2>
<p class="muted">Что нужно: ChatGPT Business, Enterprise или Edu и сайт chatgpt.com в браузере компьютера. Свои MCP-подключения OpenAI разрешает только на этих планах и только в браузере, не в приложении на телефоне. В Business подключение добавляет администратор или владелец рабочего пространства. <a href="https://help.openai.com/en/articles/12584461-connecting-custom-mcp-servers-in-chatgpt" target="_blank" rel="noopener">Справка OpenAI</a></p>
<ol>
<li>В ChatGPT откройте страницу «Плагины» (Plugins), нажмите «+» и выберите «Добавить свой MCP-сервер» (Add custom MCP server).<br><a class="go" href="https://chatgpt.com/" target="_blank" rel="noopener">Открыть ChatGPT</a><details><summary>Нет «Плагинов»? Включите «Режим разработчика»</summary><p>Настройки → «Приложения» → «Дополнительные настройки»: включите «Режим разработчика», затем «Создать» и те же поля ниже. Пункта может не быть: его не даёт ваш аккаунт или администратор рабочего пространства. Чтобы выключить, снимите тот же переключатель.</p></details></li>
<li>Заполните поля:
<div class="value"><span class="field">Поле «Название» (Name)</span><code>BezHands</code><button class="copy" type="button" data-copy="BezHands">Скопировать</button></div>
<div class="value"><span class="field">Поле «URL сервера» (Server URL)</span><code>{{.MCP}}</code><button class="copy" type="button" data-copy="{{.MCP}}">Скопировать</button></div>
В поле «Аутентификация» (Authentication) выберите OAuth. Подтвердите, что понимаете риск (I understand and want to continue), и нажмите «Создать» (Create).</li>
<li>Откроется окно входа этого хаба. Ключ не нужен: введите пароль администратора <span class="muted">(его задали при установке BezHands; <a href="#admin-password">не помните?</a>)</span>, выберите уровень доступа (подсказка ниже) и подтвердите.</li>
<li>В новом чате нажмите «+» и включите BezHands.</li>
</ol></section>
<section class="card ai" data-ai="claude"><h2>Claude</h2>
<ol>
<li>Откройте настройки Claude, раздел «Коннекторы».<br><a class="go" href="https://claude.ai/settings/connectors" target="_blank" rel="noopener">Открыть коннекторы Claude</a><br><span class="muted">Если ссылка не открылась: меню вашего профиля → «Настройки» (в новых версиях «Настроить») → «Коннекторы». В командном аккаунте коннектор добавляет владелец организации.</span></li>
<li>Нажмите «Добавить свой коннектор» (Add custom connector) и заполните поля:
<div class="value"><span class="field">Поле «Название» (Name)</span><code>BezHands</code><button class="copy" type="button" data-copy="BezHands">Скопировать</button></div>
<div class="value"><span class="field">Поле «URL удалённого MCP-сервера» (Remote MCP server URL)</span><code>{{.MCP}}</code><button class="copy" type="button" data-copy="{{.MCP}}">Скопировать</button></div>
Дополнительные настройки OAuth оставьте пустыми и нажмите «Добавить».</li>
<li>Нажмите «Подключить» (Connect). Откроется окно входа этого хаба. Ключ не нужен: введите пароль администратора <span class="muted">(его задали при установке BezHands; <a href="#admin-password">не помните?</a>)</span>, выберите уровень доступа (подсказка ниже) и подтвердите.</li>
<li>В чате нажмите «+» или значок инструментов и включите BezHands.</li>
</ol></section>
<section class="card ai program" data-ai="program"><h2>Программа на компьютере</h2>
<p>Программе нужен токен подключения. Его выдаёт панель этого хаба, сразу вместе с готовой командой или настройками.</p>
<ol>
<li>Откройте панель хаба и войдите с паролем администратора <span class="muted">(его задали при установке BezHands; <a href="#admin-password">не помните?</a>)</span>. Слева выберите раздел «Подключения».<br><a class="go" href="{{.Connections}}" target="_blank" rel="noopener">Открыть панель</a></li>
<li>Нажмите «+ Добавить подключение», придумайте название (например, <code>noutbuk</code>), выберите уровень доступа (подсказка ниже) и нажмите «Выдать токен».</li>
<li>Дальше откройте свою программу:</li>
</ol>
<details><summary>Claude Code</summary><ol>
<li>В панели в списке «Какую программу подключаете» оставьте Claude Code и нажмите «Скопировать».</li>
<li>Вставьте команду в терминал и нажмите Enter.</li>
<li>Перезапустите Claude Code.</li>
</ol></details>
<details><summary>Codex</summary><ol>
<li>В панели в списке «Какую программу подключаете» выберите Codex и нажмите «Скопировать».</li>
<li>Откройте файл <code>~/.codex/config.toml</code> (нет файла — создайте) и вставьте текст в конец.</li>
<li>Сохраните файл и перезапустите Codex.</li>
</ol></details>
<details><summary>Другая программа</summary><ol>
<li>В панели выберите свою программу или «Другая» и нажмите «Скопировать».</li>
<li>Вставьте текст в настройки MCP этой программы и перезапустите её.</li>
<li>Если программа спросит адрес отдельно:<div class="value"><span class="field">Адрес MCP (URL)</span><code>{{.MCP}}</code><button class="copy" type="button" data-copy="{{.MCP}}">Скопировать</button></div></li>
</ol></details>
<p class="muted">В скопированном тексте уже есть адрес и токен. Токен работает как пароль: не отправляйте его в чат и не публикуйте. Закрыли окно, не скопировав, — выдайте новый токен.</p></section>
<section class="card after" id="admin-password"><h2>Пароль администратора</h2>
<p>Его задали при установке BezHands; пароля по умолчанию нет. Эта страница пароль не показывает.</p>
<details id="admin-password-help"><summary>Не помните пароль?</summary>
<p>На компьютере, где установлен хаб, пароль записан в файле настроек. Установка для всей системы:</p>
<div class="value"><code>sudo grep ADMIN_PASSWORD /etc/gptadmin/gptadmin.env</code><button class="copy" type="button" data-copy="sudo grep ADMIN_PASSWORD /etc/gptadmin/gptadmin.env">Скопировать</button></div>
<p>Установка для одного пользователя:</p>
<div class="value"><code>grep ADMIN_PASSWORD ~/.config/gptadmin/gptadmin.env</code><button class="copy" type="button" data-copy="grep ADMIN_PASSWORD ~/.config/gptadmin/gptadmin.env">Скопировать</button></div>
<p>На Windows пароль показан в конце установки. Если BezHands ставили не вы, спросите того, кто ставил. Не пересылайте этот файл целиком: в нём есть и другие секреты.</p></details></section>
<section class="card after"><h2>Какой уровень доступа выбрать</h2>
<p>Для осторожного начала выберите «Только чтение»: в окне входа по умолчанию может стоять «Владелец», переключите. На этом уровне ИИ без спроса только смотрит список машин, их состояние и файлы, а команды не запускает и ничего не меняет; когда понадобится чинить, подключите его заново с уровнем «Работник».</p></section>
<section class="card after"><h2>Проверьте подключение</h2>
<p>Напишите ИИ первое задание:</p>
<div class="value"><code>Покажи, какие машины подключены к BezHands. Ничего не изменяй.</code><button class="copy" type="button" data-copy="Покажи, какие машины подключены к BezHands. Ничего не изменяй.">Скопировать</button></div>
<p>Правильный ответ: ИИ обращается к BezHands и перечисляет машины по именам, как в панели в разделе «Машины и MCP». На новом хабе, где машин ещё нет, правильный ответ — «машин пока нет»: ИИ до хаба достучался. Если ИИ отвечает, что не видит BezHands, проверьте, что BezHands включён в этом чате, и подключите заново.</p>
<p>Если сервер перестал отвечать — ИИ только посмотрит и расскажет:</p>
<div class="value"><code>Мой сервер перестал отвечать. Посмотри, что с ним, и найди причину. Ничего не изменяй и не перезапускай.</code><button class="copy" type="button" data-copy="Мой сервер перестал отвечать. Посмотри, что с ним, и найди причину. Ничего не изменяй и не перезапускай.">Скопировать</button></div>
<p class="muted">Если не отвечает сам хаб, ИИ до машин не достучится: проверьте, что компьютер с хабом включён и в сети.</p>
<p>Пример настоящей задачи, когда сломался сайт:</p>
<div class="value"><code>Мой сайт example.com не открывается. Найди причину, ничего не изменяй.</code><button class="copy" type="button" data-copy="Мой сайт example.com не открывается. Найди причину, ничего не изменяй.">Скопировать</button></div>
<p class="muted">Вместо example.com напишите адрес своего сайта. ИИ посмотрит службы и журналы на машинах и расскажет, что нашёл.</p></section>
<section class="card"><details><summary>Для разработчиков</summary>
<p>Подключение по MCP (Streamable HTTP) с OAuth 2.1 (Authorization Code + PKCE). Те же данные для программ: <a href="{{.Manifest}}">{{.Manifest}}</a>.</p>
<ul><li>MCP: <code>{{.MCP}}</code></li>
<li>OAuth: <a href="{{.OAuthMeta}}">{{.OAuthMeta}}</a></li>
<li>Схема действий для Custom GPT: <a href="{{.OpenAPI}}">{{.OpenAPI}}</a></li></ul></details></section>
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
  var done = function () { button.textContent = 'Скопировано'; setTimeout(function () { button.textContent = 'Скопировать'; }, 1500); };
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
`))
