# Интеграции

В официальном публичном развёртывании используйте `https://mcp.bezrabotnyi.com`
как идентификатор OAuth/MCP, а `https://mcp.bezrabotnyi.com/mcp` — как
MCP-эндпоинт. Сгенерированные FRP имена хостов `u-*` — это транспортные адреса;
официальные клиенты ChatGPT и Codex не должны использовать их как идентификатор
сервера. Если изменились метаданные OAuth или ChatGPT держит старую
конфигурацию приложения, создайте приложение заново: обновление Actions не
обязательно перечитывает сохранённые метаданные. При повторном подключении
запросите `gptadmin.read gptadmin.exec offline_access`.

Есть четыре способа подключить ИИ-клиент к вашему Server BezHands.

| # | Адаптер | Для чего подходит | Авторизация |
|---|---------|-------------------|-------------|
| 1 | [OpenAI Action](#1-openai-action-custom-gpt) | Custom GPT в ChatGPT (Plus/Team/Desktop) | OAuth-подключение |
| 2 | [Удалённый MCP](#2-удалённый-mcp-streamable-http) | Claude Desktop / Codex / OpenCode / Mavis | Bearer JWT (OAuth) |
| 3 | [OAuth-авторизация](#3-oauth-авторизация) | процесс авторизации для №1 и №2 | PKCE S256 |
| 4 | [Расширение для браузера](#4-расширение-для-браузера) | DeepSeek / Z.ai / Qwen / Алиса / любой веб-чат | страница подключения Server |

Все четыре ведут к одному Server и одним и тем же инструментам. См. также [ADAPTERS.md](./ADAPTERS.md) (более ранний обзор трёх способов) и GPTADMIN_INSTRUCTIONS.md (справочник только для чтения для ИИ-агентов).

---

<a id="1-openai-action-custom-gpt"></a>

## 1. OpenAI Action (Custom GPT)

**Когда использовать.** Только для клиентов семейства ChatGPT: `chat.openai.com`, ChatGPT Desktop, Plus/Team, а также для любого инструмента, который импортирует схему OpenAPI 3.x. Выбирайте этот вариант, если нужен Custom GPT, который обращается к вашему Server без почасовых квот на вызовы инструментов, как у Codex.

**Протокол.** REST + OpenAPI 3.1, авторизация Bearer. Последовательность через ретранслятор: `/mcp-relay/servers → /mcp-relay/tools → /mcp-relay/call`; `job` опрашивает фоновые задачи. Старые длинные имена по-прежнему принимаются, но в схеме не объявляются.

**URL схемы.** `https://<your-server>/actions/openapi.yaml` — основная спецификация для Custom GPT, которую Server отдаёт в актуальном виде. Схема отдельного MCP-сервера доступна по адресу `https://<your-server>/server/{slug}/actions/openapi.yaml`.

### Как подключить

1. Откройте `https://chatgpt.com/gpts/editor` → **Create** или откройте существующий GPT.
2. **Configure → Actions → Create new action.**
3. **Import OpenAPI by URL** → `https://<your-server>/actions/openapi.yaml`.
4. **Authentication** → выберите OAuth и пройдите авторизацию на странице подключения Server. Рекомендуемый вариант — OAuth Authorization Code + PKCE.
5. **Save.** Теперь в Custom GPT доступна работа через ретранслятор в виде действий.

### Запасной вариант с Bearer и диагностика токенов

Для именованного неинтерактивного подключения Custom GPT административный Server
может выдать управляемый bearer-токен `gptk_…`. Укажите этот токен в настройках
Action и используйте публичный HTTPS-адрес схемы; `localhost` в ChatGPT
использовать нельзя. Запасной вариант из CLI, `bezhands issue-token`, тоже
совместим с Server: он привязывает и JWT `aud`, и `resource` к публичному
MCP-ресурсу.

Для учётных данных CLI только на чтение команда
`bezhands issue-token NAME --readonly` по умолчанию не выпускает и не показывает
токен. Добавьте `--no-save`, чтобы вывести его без записи в конфигурацию, или
`--save`, чтобы явно сохранить и вывести. При использовании `--no-save` ключ
подписи уже должен существовать.

`PUBLIC_ORIGIN` — это issuer (публичный origin), а `MCP_RESOURCE` — точная
ожидаемая аудитория OAuth и защищаемый ресурс. Оба значения должны совпадать с
публичным HTTPS-адресом без косой черты в конце. Установщик хранит материалы
подписи в конфигурации Server; клиентам не нужно копировать или настраивать
внутренний ключ подписи.

Схема `/actions/openapi.yaml` по умолчанию намеренно содержит одну схему
безопасности Bearer и только `discover → schema → execute → job`. Этот вариант
через ретранслятор — основной для импорта в Custom GPT; приём вебхуков и
заголовки, нужные только для подтверждений, в схему по умолчанию не входят.

### Дополнительные виртуальные MCP

`network-proxy` и `webhooks` по умолчанию выключены. Администратор может
посмотреть их список и включить их через API Server с авторизацией:

```bash
curl -H "Authorization: Bearer <admin-credential>" https://<your-server>/admin/api/virtual-mcps
curl -X PUT -H "Authorization: Bearer <admin-credential>" -H 'Content-Type: application/json' \
  https://<your-server>/admin/api/virtual-mcps/webhooks -d '{"enabled":true}'
```

После включения они появляются в `discover` и получают обычные изолированные
адреса: `/server/network-proxy/mcp`, `/server/network-proxy/actions/openapi.yaml`,
`/server/webhooks/mcp` и `/server/webhooks/actions/openapi.yaml`. Прежде чем
отдавать их клиенту, привяжите профиль доступа к виртуальному серверу и его
отдельным инструментам.

### Пример

```bash
curl -sS -X GET https://<your-server>/mcp-relay/servers \
  -H "Authorization: Bearer <scoped-connection>" \
  -H "Content-Type: application/json" -d '{}'
```

```text
POST /mcp-relay/call
{
  "target": "shell:admin-node-100",
  "tool": "shell_exec",
  "args": { "cmd": "uptime" }
}
```

> **Какое подключение выбрать.** Поддерживаемый способ подключения клиентов —
> OAuth. Он даёт отдельные права каждому клиенту, замену ключей, аудит и отзыв
> доступа без копирования служебных учётных данных в конфигурацию клиента.

### Решение проблем

- **«Action not found»** — ChatGPT не может открыть URL схемы. Server должен быть доступен по публичному HTTPS (Cloudflare Tunnel, публичный домен или зеркало вроде `became.bezrabotnyi.com`); `http://localhost` не подойдёт.
- **401 на каждый вызов** — снова откройте страницу подключения Server и пройдите
  OAuth; истёкшее или не подходящее по параметрам подключение нужно обновить.
- **Схема импортируется, но инструментов не видно** — редактор GPT агрессивно кэширует схемы. Импортируйте заново.
- **Подробности** — полный список операций смотрите в самой схеме `/actions/openapi.yaml`.

---

<a id="2-mcp-remote-streamable-http"></a>

## 2. Удалённый MCP (Streamable HTTP)

**Когда использовать.** Для любого клиента с поддержкой MCP: Claude Desktop, Codex, OpenCode, Mavis, Cherry Studio, современные ИИ-IDE и CLI. Это основной адаптер для ИИ-инструментов образца 2026 года.

**Протокол.** MCP поверх Streamable HTTP, JSON-RPC 2.0.

**Эндпоинт.** `POST https://<your-server>/mcp` (а также `GET` для обнаружения `initialize`).

**Авторизация.** Короткоживущее OAuth-подключение с ограниченными правами,
которое выдаёт Server; публичный origin Server и MCP-ресурс привязываются в
процессе авторизации. Как его получить, описано в
[§3](#3-oauth-авторизация).

> `/mcp` принимает MCP-подключения, выданные через OAuth. При локальной
> разработке авторизация может быть смягчена на `http://localhost:<port>/mcp` на
> самом хосте Server.

### Как подключить

#### Claude Desktop — `claude_desktop_config.json`

```json
{
  "mcpServers": {
    "gptadmin": {
      "type": "http",
      "url": "https://<your-server>/mcp",
      "headers": {
        "Authorization": "Bearer  <paste JWT here>"
      }
    }
  }
}
```

Перезапустите Claude Desktop. Сервер `gptadmin` предоставляет `discover`, `schema`, `execute`, `job`, `inspect` и `ui`.

#### Mavis

```bash
mavis mcp add gptadmin '{"url":"https://<your-server>/mcp"}'
mavis mcp auth login gptadmin     # открывает браузер → OAuth → записывает JWT
```

#### Codex / OpenCode / другие

Всё так же: MCP-сервер типа HTTP с адресом `https://<your-server>/mcp` и заголовком `Authorization: Bearer <JWT>`.

### Обнаружение OAuth

Современные MCP-клиенты сами находят сервер авторизации:

```bash
curl -sS https://<your-server>/.well-known/oauth-authorization-server
```

```json
{
  "issuer": "https://<your-server>",
  "authorization_endpoint": "https://<your-server>/oauth/authorize",
  "token_endpoint": "https://<your-server>/oauth/token",
  "response_types_supported": ["code"],
  "grant_types_supported": ["authorization_code", "refresh_token"],
  "code_challenge_methods_supported": ["S256"],
  "token_endpoint_auth_methods_supported": ["none"],
  "client_id_metadata_document_supported": true,
  "registration_endpoint": "https://<your-server>/register",
  "scopes_supported": ["gptadmin.read", "gptadmin.exec", "offline_access"]
}
```

Клиенты с поддержкой [RFC 8414](https://www.rfc-editor.org/rfc/rfc8414) / [RFC 9728](https://www.rfc-editor.org/rfc/rfc9728) запрашивают этот документ, регистрируются через `/register`, проходят PKCE `authorize → callback → token` и показывают страницу согласия самого Server.

Чтобы OAuth-подключение ChatGPT продолжало работать после истечения первого
access-токена, нужны `offline_access` и grant `refresh_token`. BezHands при
каждом использовании заменяет refresh-токен: клиент получает новый, а Server
хранит только его дайджест, поэтому авторизация переживает перезапуск Server.
Подключения, созданные до появления этой возможности, нужно один раз
авторизовать заново: добавить refresh-токен в уже выданную сессию сервер не
может.

### Решение проблем

- **401 на каждый запрос** — подключение истекло или было выдано другим Server.
  Пройдите OAuth ещё раз.
- **«Transport not supported»** — клиент умеет только stdio. Оберните подключение в `mcp-remote` (`npx -y mcp-remote https://<your-server>/mcp`) или выберите другой адаптер.
- **Поток зависает посреди вызова** — корпоративный прокси буферизует SSE и chunked-ответы. Включите на клиенте режим опроса или используйте туннель без буферизации.

---

<a id="3-oauth-handshake"></a>

## 3. OAuth-авторизация

**Когда использовать.** Когда вам или MCP-клиенту нужно подключение с
ограниченными правами к `/mcp` (адаптер №2) или нужно авторизовать OpenAI
Action (адаптер №1). Это **не** клиентский адаптер, а общий этап для двух
других.

**Тип разрешения.** `authorization_code` с PKCE. **Только `S256`** — verifier в открытом виде отклоняется.

**Права (scopes).**

- `gptadmin.read` — просмотр списков серверов и инструментов, чтение ресурсов и задач.
- `gptadmin.exec` — выполнение инструментов (`execute`), постановка задач в очередь.

Страница `/oauth/authorize` на Server показывает запрошенные права; для согласия пользователь вводит пароль администратора.

### Эндпоинты

| Эндпоинт | Метод | Назначение |
|----------|-------|------------|
| `/.well-known/oauth-authorization-server` | `GET` | Метаданные issuer по RFC 8414. |
| `/.well-known/oauth-protected-resource` | `GET` | Метаданные ресурса по RFC 9728. |
| `/register` | `POST` | Динамическая регистрация клиента — возвращает `client_id = "chatgpt-dynamic"`. |
| `/oauth/authorize` | `GET` | Показывает страницу согласия (открывается в браузере). |
| `/oauth/authorize` | `POST` | Принимает форму согласия (`password` = пароль администратора). |
| `/oauth/token` | `POST` | Обменивает `code` + `code_verifier` на JWT `access_token`. |

### Последовательность

1. Клиент генерирует `code_verifier` (случайная строка, 43–128 символов) и
   `code_challenge = BASE64URL(SHA256(verifier))`.
2. Клиент выполняет `POST /register` с `redirect_uris` (например,
   `https://chatgpt.com/connector/oauth/...` или
   `http://127.0.0.1:<port>/callback` для локальных CLI-клиентов) → получает `client_id`.
3. Браузер открывает `GET /oauth/authorize?response_type=code&client_id=...&redirect_uri=...&code_challenge=...&code_challenge_method=S256&resource=<hub>&scope=gptadmin.read+gptadmin.exec`.
4. Пользователь проверяет права → вводит пароль администратора → отправляет форму.
5. Server отвечает редиректом 302 на `redirect_uri?code=...&state=...`.
6. Клиент выполняет `POST /oauth/token` с `code`, `code_verifier`, `redirect_uri`, `client_id` → получает `access_token` (JWT) → сохраняет его в конфигурацию MCP.
7. Каждый вызов `/mcp`: `Authorization: Bearer <access_token>`.

### Структура JWT

```json
{
  "sub": "<user-entered name, optional>",
  "client_id": "chatgpt-dynamic",
  "scope": "gptadmin.read gptadmin.exec",
  "iss": "<PUBLIC_ORIGIN>",
  "aud": "<MCP_RESOURCE>",
  "iat": 1719820000,
  "exp": 1719863200
}
```

> **Разрешённые redirect URI.** По умолчанию `/oauth/authorize` принимает только `https://chatgpt.com/.../connector/oauth/...` и `*.chatgpt.com`. Для других клиентов настройте список разрешённых OAuth-редиректов Server на Go.

### Решение проблем

- **`invalid_request: invalid redirect_uri`** — адреса нет в списке разрешённых. Используйте стандартный `https://chatgpt.com/connector/oauth/...` или расширьте список на Server.
- **`invalid_grant` на `/oauth/token`** — `code_verifier` не соответствует `code_challenge`, не совпадает привязка клиента и redirect URI или истекли 5 минут действия кода. Заново пройдите `/oauth/authorize`.
- **«expired» на каждый вызов** — срок жизни JWT — 12 часов. Большинство MCP-клиентов незаметно запускают авторизацию повторно.
- **Отозвать всё** — в панели администратора `https://<your-server>/admin`
  действие **Security → Revoke all** аннулирует все действующие клиентские
  подключения.

---

<a id="4-browser-extension"></a>

## 4. Расширение для браузера

**Когда использовать.** Веб-чаты без встроенной поддержки MCP: DeepSeek, Z.ai, Qwen, Tongyi, Яндекс Алиса, ChatGPT (бесплатный тариф). Userscript вставляет в чат точные инструкции по целям и инструментам, в том числе по Code Mode — для составления многошаговых MCP-вызовов и обработки их результатов.

**Артефакт.** `public/mcp-bridge.user.js` — userscript для Tampermonkey / Userscripts.

### Как подключить

1. **Установите менеджер userscript'ов:**
   - Chrome / Edge / Brave на компьютере → [Tampermonkey](https://www.tampermonkey.net/).
     В Chrome 138+ включите разрешение **Allow User Scripts** на странице
     сведений о расширении Tampermonkey.
   - iPhone / iPad → Safari + приложение [Userscripts](https://apps.apple.com/app/userscripts/id1463298887); включите его в Safari → Extensions.
   - Android → Firefox из Google Play + Tampermonkey с [tampermonkey.net](https://www.tampermonkey.net/).
2. **Установите скрипт** — откройте `https://<your-server>/mcp-bridge.user.js` (или публичный URL установки, указанный ниже). Tampermonkey прочитает метаданные обновления; выберите **Install** или **Overwrite**.
3. **Подключите Server:** нажмите <kbd>Alt</kbd>+<kbd>K</kbd> (или значок ключа в правом нижнем углу), проверьте URL Server и выберите **Connect with OAuth**. Подтвердите доступ во всплывающем окне Server. Bridge хранит access-токен в хранилище Tampermonkey; никогда не вставляйте пароль или токен Server в чат.

### Как это работает

Панель по умолчанию находится в правом нижнем углу и предлагает два действия для настройки:

- **MCP All** (`Alt+M`) — загружает инструкции профиля этого Server и список доступных ID целей, затем вставляет стартовый промпт в чат. При первом использовании при необходимости запускается OAuth, после авторизации действие продолжается. Схемы всех целей не загружаются.
- **MCP Tools** — выбирает одну цель и вставляет только её актуальные инструкции и описания инструментов.

Эти кнопки только передают инструкции; сам вызов инструмента всё равно должна сделать модель. Для прямого вызова она возвращает JSON в fenced-блоке `mcp`, а Bridge выполняет эту команду. Для нескольких независимых команд используйте один блок Code Mode `hub.exec` и запускайте их вместе через `await Promise.all([...])`; последовательный `await` нужен только тогда, когда вызов зависит от предыдущего результата. Результат Bridge вставляет в чат. Отдельные блоки `mcp` запускаются отдельными нажатиями и параллельно сами не выполняются.

Промпт вставляется до необязательного копирования в буфер обмена, поэтому медленное разрешение на доступ к буферу не оставит настройку в состоянии «Loading».

### Поддерживаемые сайты (по директивам `@match`)

| Сайт | Статус |
|------|--------|
| `chatgpt.com` | Полная поддержка |
| `chat.deepseek.com` | Полная поддержка |
| `chat.z.ai` | Полная поддержка |
| `tongyi.aliyun.com` | Полная поддержка |
| `qwenlm.github.io`, `chat.qwenlm.ai`, `chat.qwen.ai` | Полная поддержка |
| `ya.ru`, `yandex.ru`, `alice.yandex.ru`, `chat.yandex.ru` | Полная поддержка |

Чтобы добавить новый сайт, допишите строку `@match` в `public/mcp-bridge.user.js`, проверьте селекторы поля ввода, опубликуйте обновлённый файл и переустановите или обновите userscript.

### Решение проблем

- **Кнопки не появляются** — включите менеджер userscript'ов для сайта, включите в Chrome разрешение **Allow User Scripts**, затем проверьте Tampermonkey → MCP Bridge → Errors.
- **Bridge сообщает, что Server не подключён** — нажмите **Connect with OAuth** в настройках и завершите авторизацию во всплывающем окне.
- **Одна из MCP-целей недоступна** — MCP All всё равно загрузит промпт Server и ID целей; повторите загрузку схемы через **MCP Tools** или получите её внутри Code Mode.
- **Ничего не вставляется автоматически** — ИИ вывел код без ограждения ` ```mcp `. Попросите его: *«respond with the call inside a fenced block tagged `mcp`.»* Запасной вариант: вставьте из буфера обмена.
- **`GM_xmlhttpRequest` заблокирован** — обновите скрипт до текущей версии и убедитесь, что в метаданных есть `@grant GM_xmlhttpRequest` и `@connect mcp.bezrabotnyi.com`.

---

## Общие проблемы всех адаптеров

- **Где учётные данные?** Ими управляют Server и его страница подключения. Не
  извлекайте служебные учётные данные с хоста Server; если нужно, отзовите
  именованное клиентское подключение в разделе **Security** и создайте заново.
- **Server недоступен из ChatGPT / Claude / вашего клиента** — нужен публичный HTTPS. Localhost и адреса локальной сети годятся для ручной проверки, но не для ChatGPT Actions и удалённых MCP-клиентов. Используйте Cloudflare Tunnel (см. [TUNNELS.md](./TUNNELS_DOCS.md)) или обратный прокси с настоящим доменом.
- **MCP подключается, но каждый инструмент отвечает «unauthorized»** — откройте в браузере `https://<your-server>/.well-known/oauth-authorization-server`; если там 404, в вашей сборке Server не включены OAuth-маршруты. Проверьте, что работает актуальный Server на Go и что OAuth-подключение завершено.
- **Custom GPT не видит действие** — проверьте, что URL схемы доступен извне: `curl -I https://<your-server>/actions/openapi.yaml` не из вашей сети. Если 4xx/5xx, туннель или DNS не указывают на Server.
- **Расширение браузера не встраивается** — проверьте разрешения менеджера userscript'ов: в Tampermonkey Dashboard должно быть включено «Allow user scripts»; iOS Safari → Settings → Safari → Extensions → Userscripts → Allow; Android Firefox → дополнение включено для текущего сайта.
- **Страница согласия OAuth отвечает 500** — `PUBLIC_ORIGIN` в `config/gptadmin.env` не совпадает с URL, по которому обращается клиент. Укажите **точный** origin (схема + хост + порт), который использует клиент.
- **Быстрый выбор по клиенту.** ChatGPT (Plus/Team/Custom GPT) → [§1](#1-openai-action-custom-gpt). Claude Desktop / Codex / OpenCode / Mavis → [§2](#2-удалённый-mcp-streamable-http). Бесплатный веб-чат (DeepSeek / Z.ai / Qwen / Алиса / бесплатный ChatGPT) → [§4](#4-расширение-для-браузера). Всё ещё не получается → [FAQ](./FAQ.md), [SECURITY_DOCS.md](./SECURITY_DOCS.md) или справочные панели в разделах `https://<your-server>/admin`.


## Защищённый MCP-прокси/ретранслятор

Если интеграция нужна для одной задачи, можно открыть наружу один зарегистрированный MCP-сервер вместо всего ретранслятора BezHands. У каждого сервера есть:

```text
/server/{slug}/mcp
/server/{slug}/actions/openapi.yaml
/server/{slug}/actions/tools/{tool_name}
```

Для Custom GPT, которому нужен доступ только к OpenMemory, используйте `/server/openmemory/actions/openapi.yaml`, а для MCP-совместимых клиентов — `/server/openmemory/mcp`. Схема OpenAPI генерируется из `tools/list` выбранного сервера, поэтому всегда соответствует реальным MCP-инструментам.

См. [MCP Proxy Relay](./MCP_PROXY_RELAY.md).
