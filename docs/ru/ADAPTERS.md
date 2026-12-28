# Адаптеры

Server даёт ИИ **три способа** подключения. Server и возможности одни и те же —
выбирайте тот, что подходит вашему ИИ.

| Адаптер | Для кого | Как |
|---------|----------|-----|
| [MCP-клиент](#1-mcp-клиент) | Claude Desktop, Codex, OpenCode | удалённый MCP (SSE) на `/mcp` |
| [Расширение для браузера](#2-расширение-для-браузера) | DeepSeek, Z.ai, Qwen, Алиса, ChatGPT (бесплатный) | userscript (Tampermonkey/Firefox) |
| [OpenAI Action](#3-openai-action) | Custom GPT в ChatGPT, Open WebUI | генерируемая схема OpenAPI; Bearer или OAuth на выбор |

---

<a id="1-mcp-client"></a>

## 1. MCP-клиент

**Для кого:** Claude Desktop, Codex, OpenCode и любой клиент с поддержкой MCP.

**Протокол:** удалённый MCP по SSE (Streamable HTTP).

**Эндпоинт:** `https://your-server.example/mcp` (узнать его можно через
`/connect`). Управляемый плагин BezHands из этого репозитория по умолчанию
использует `https://mcp.bezrabotnyi.com/mcp`. В отдельной установке нужно явно
выбрать и использовать собственный стабильный публичный origin.

### Настройка

Добавьте Server как MCP-сервер в конфигурацию клиента. Для Claude Desktop
отредактируйте `claude_desktop_config.json`:

```json
{
  "mcpServers": {
    "gptadmin": {
      "type": "http",
      "url": "https://your-server.example/mcp"
    }
  }
}
```

Для Codex / OpenCode та же конфигурация вносится в их настройки MCP.

Перезапустите клиент. Должны появиться инструменты `gptadmin` (shell_exec,
работа с файлами, systemd и т. д.).

### Примечания

- `/mcp` использует OAuth Authorization Code + PKCE. Начните с `/connect` или
  метаданных `/.well-known/oauth-authorization-server`; внутренние bearer-значения
  никогда не копируются в конфигурацию клиента. См.
  [Конфигурация → OAuth](./CONFIGURATION.md#oauth).
- При локальной разработке используйте тот же OAuth с Server на loopback-адресе.

### Сохранение авторизации

MCP-клиент, прошедший авторизацию, должен хранить достаточно состояния сессии,
чтобы обновить или восстановить авторизацию, не заставляя оператора настраивать
всё заново. В частности, перезапуск коннектора, перезапуск клиента или обычное
обновление токена не должны приводить к тому, что настроенное подключение
GPTADMIN не может вызвать `discover`.

Если Codex сообщает `reauthentication_required` или об отсутствии refresh-состояния,
один раз переподключитесь средствами клиента, чтобы восстановить доступ; не
вставляйте в клиент внутренние учётные данные Server. Если изменились метаданные
OAuth или «замороженная» конфигурация приложения ChatGPT, создайте приложение
или подключение заново: обновление Actions не обязательно обновляет сохранённые
метаданные OAuth. При переподключении запросите
`gptadmin.read gptadmin.exec offline_access`. Считайте такое сообщение дефектом
жизненного цикла коннектора, пока не выяснено, на каком уровне проблема. Перед
развёртыванием связанного исправления проверьте новую авторизацию, заданный
сценарий перезапуска/обновления и настоящий безобидный вызов
`discover -> schema -> execute`. Какие доказательства требуются, описано в
[Integration Control Contract](../INTEGRATION_CONTROL_CONTRACT.md#authorization-durability).

---

<a id="2-browser-extension"></a>

## 2. Расширение для браузера

**Для кого:** DeepSeek, Z.ai, Qwen, Яндекс Алиса, ChatGPT (бесплатный тариф) —
любой бесплатный веб-чат.

**Протокол:** userscript (работает в браузере через Tampermonkey/Firefox).

**Установить:** https://raw.githubusercontent.com/megamen32/bezhands/main/public/mcp-bridge.user.js

### Как это работает

Userscript добавляет в интерфейс веб-чата две кнопки:
- **MCP All** (`Alt+M`) — вставляет инструкции профиля вашего Server и список
  доступных ID целей. Схемы инструментов всех целей не загружаются.
- **MCP Tools** — открывает панель, где можно выбрать одну цель и загрузить
  точную документацию по её инструментам.

В Chrome 138+ включите у Tampermonkey разрешение **Allow User Scripts**. При
первом использовании **MCP All** открывает страницу OAuth-авторизации Server;
после подтверждения он загружает в чат инструкции Server и ID целей этого
пользователя. Это настройка, а не вызов инструмента.

Когда ИИ отвечает блоком кода ` ```mcp ` с JSON-командой, скрипт добавляет к нему кнопку запуска. После нажатия на неё (или без нажатия, только если вы сами включили Auto-execute) скрипт:
1. подсвечивает блок;
2. отправляет вызов на ваш Server;
3. вставляет результат обратно в чат.

Для нескольких независимых команд используйте один блок Code Mode `hub.exec` с
`await Promise.all([...])`; последовательный `await` нужен только для вызовов,
зависящих от предыдущих результатов. Отдельные блоки `mcp` запускаются
отдельными нажатиями.

### Настройка на разных платформах

| Платформа | Менеджер | Что сделать |
|-----------|----------|-------------|
| macOS / Windows / Linux | Chrome + [Tampermonkey](https://www.tampermonkey.net/) | Установите Tampermonkey из Chrome Web Store, затем перейдите по ссылке установки. |
| iPhone | Safari + [Userscripts](https://apps.apple.com/app/userscripts/id1463298887) | Установите приложение Userscripts, включите его в Safari → Extensions, затем установите скрипт. |
| Android | Firefox + Tampermonkey | Установите Firefox из Google Play, добавьте Tampermonkey, затем установите скрипт. |

### Конфигурация

Нажмите `Alt+K` (или значок ключа в правом нижнем углу) и проверьте:
- **Bridge URL** — настроенный URL вашего Server (`https://your-server.example`);
  управляемое развёртывание использует `https://mcp.bezrabotnyi.com`.
- Выберите **Connect with OAuth** и подтвердите доступ во всплывающем окне
  Server; не вставляйте в чат внутренние учётные данные Server или агента.

### Поддерживаемые сайты

| Сайт | Статус |
|------|--------|
| chatgpt.com | Полная поддержка |
| chat.deepseek.com | Полная поддержка |
| chat.z.ai | Полная поддержка |
| chat.qwen.ai / chat.qwenlm.ai / qwenlm.github.io | Полная поддержка |
| tongyi.aliyun.com | Полная поддержка |
| ya.ru / yandex.ru / alice.yandex.ru / chat.yandex.ru | Полная поддержка |

> Если автоматическая вставка не сработала (на некоторых сайтах такое изредка
> бывает), промпт всегда лежит в буфере обмена — просто нажмите `Ctrl+V` / `Cmd+V`.

---

<a id="3-openai-action"></a>

## 3. OpenAI Action

**Для кого:** Custom GPT в ChatGPT, Open WebUI.

**Протокол:** REST + генерируемая схема OpenAPI. Custom GPT Actions используют
URL схемы, который вы импортируете; нативные MCP-клиенты вместо этого работают
через `/mcp`.

**URL схем:**

- Весь Server: `https://your-server.example/actions/openapi.yaml`
- Один MCP-сервер: `https://your-server.example/server/{slug}/actions/openapi.yaml`

Server генерирует эти схемы из текущего списка MCP-инструментов. Импортируйте
нужный URL; править схему для Custom GPT вручную не нужно.

### Настройка (Custom GPT в ChatGPT)

1. Откройте https://chatgpt.com/gpts/editor
2. Создайте или откройте GPT → Configure → Actions → Create new action
3. Импортируйте OpenAPI по URL: `https://your-server.example/actions/openapi.yaml`.
   Это сгенерированная общая схема всего Server. Для одного MCP-сервера
   импортируйте вместо неё `/server/{slug}/actions/openapi.yaml`.
4. Выберите способ авторизации:

   - **Bearer** — выберите **API key** → **Bearer** и вставьте только значение
     токена с ограниченными правами, выданного Server.
   - **OAuth** — выберите **OAuth** и используйте эндпоинты authorize/token по
     адресу Server.

Bearer — самый короткий путь, если GPT нужен только токен с ограниченными
правами. OAuth лучше, когда GPT должен проходить вход через Server.

5. Сохраните и проверьте операции кнопкой **Test**. При первом вызове ChatGPT
   один раз просит подтвердить исходящий запрос; подтвердите и убедитесь на
   безобидном действии, что сгенерированная схема работает.

### OAuth для Custom GPT

OAuth в Custom GPT использует Authorization Code. Выберите **OAuth** в окне
авторизации Action и укажите адреса публичного Server:

- authorization URL: `https://your-server.example/oauth/authorize`;
- token URL: `https://your-server.example/oauth/token`;
- client ID: постоянная метка этого GPT (например, `chatgpt-custom-gpt`);
- scopes: `gptadmin.read gptadmin.exec offline_access` (убирайте `gptadmin.exec`
  только для намеренно созданного подключения только на чтение).

Callback-адрес подставляет ChatGPT. Некоторые версии редактора Custom GPT не
передают параметры PKCE, поэтому Server принимает такой совместимый вариант
Authorization Code только для callback-адресов строго вида
`https://chat.openai.com/aip/g-.../oauth/callback`. Все остальные OAuth-клиенты
обязаны использовать PKCE S256.
На странице авторизации Server войдите, дождитесь редиректа и снова выполните
безобидное тестовое действие. Если изменились метаданные OAuth или
«замороженное» приложение ChatGPT, создайте приложение заново и авторизуйте его:
одного обновления Actions для обновления метаданных может не хватить. Server
отклоняет токен, у которого issuer, audience, resource, подпись или key id не
соответствуют его каноническому публичному origin.

### Диагностика 401 без раскрытия учётных данных

Запустите команду ниже на той же установке, где работает Server. Она выводит
только пути конфигурации, нормализованные issuer/audience/resource, отпечаток
ключа подписи и отдельный результат локальной проверки; переданный JWT и секрет
подписи не печатаются.

```bash
bezhands auth-diagnose --token '<paste-token-here>'
```

Если токен работает с публичным URL, но не с loopback (или наоборот), проверьте,
что origin, resource и настройки подписи Server берутся из одного файла
конфигурации, затем перезапустите Server и выпустите новый токен. Не указывайте
в Custom GPT адрес `127.0.0.1`.

### Настройка (Open WebUI)

Добавьте Server как эндпоинт инструмента/функции в настройках Open WebUI:
- URL: `https://your-server.example/mcp-relay`
- Схема OpenAPI: импортируйте из `https://your-server.example/actions/openapi.yaml`
- Авторизация: bearer-токен с ограниченными правами или OAuth Authorization Code
  + PKCE по метаданным Server, если клиент поддерживает динамическую регистрацию.

### Почему «без лимитов Codex»

У Custom GPT Actions нет почасовых квот на вызовы инструментов, как у Codex.
Пока ваш Server работает, ChatGPT может обращаться к нему столько, сколько нужно.

---

## Какой адаптер выбрать?

- Работаете напрямую в **Claude Desktop / Codex / OpenCode**? → **MCP-клиент**
- Хотите пользоваться **бесплатными веб-чатами** (DeepSeek, Z.ai, Qwen, Алиса)? → **Расширение для браузера**
- У вас **ChatGPT Plus** и нужен свой Custom GPT? → **OpenAI Action**

Все три дают одинаковые возможности: Server не важно, через какой адаптер пришёл
ИИ. Почему так — см. [Архитектуру](./ARCHITECTURE.md).
