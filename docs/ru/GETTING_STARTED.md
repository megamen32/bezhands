# Начало работы

Установите BezHands, подключите свой ИИ и выполните первую команду — это займёт несколько минут.

## 1. Установите Server

На машине, где будет работать Server (ваш ПК, VPS или сервер):

```bash
# Linux / macOS — режим user/system определяется автоматически
curl -s https://became.bezrabotnyi.com/install.sh | bash
```

```powershell
# Windows (PowerShell, права администратора не нужны)
iwr -UseBasicParsing https://became.bezrabotnyi.com/install_win.ps1 | ForEach-Object { [Text.Encoding]::UTF8.GetString($_.RawContentStream.ToArray()).TrimStart([char]0xFEFF) } | iex
```

Установщик создаёт Server, при необходимости поднимает туннель и выводит один
**URL Server**. Сохраните его: через него вы будете подключаться. Управляемый
плагин BezHands использует каноническую identity `https://mcp.bezrabotnyi.com` и
эндпоинт `https://mcp.bezrabotnyi.com/mcp`; отдельная установка использует
собственный постоянный публичный URL Server.

> Домен не нужен: выберите вариант с автоматическим туннелем (FRP или
> Cloudflare) — и получите публичный URL. См. [Туннели](./TUNNELS_DOCS.md).

## 2. Установите агент на целевую машину

Чтобы развернуть новый исполнитель на Linux или macOS, замените `https://hub.example` на HTTPS-адрес вашего управляющего Server:

```bash
curl -fsSL https://raw.githubusercontent.com/megamen32/bezhands/main/deploy/install.sh | GPTADMIN_INSTALL_SILENT=1 GPTADMIN_INSTALL_MODE=user GPTADMIN_INSTALL_ROLE=client GPTADMIN_SETUP_HUB_URL=https://hub.example bash
```

Интерактивная команда без параметров устанавливает Full. Для [управляемого исполнителя](./SHELLMCP.md#установка-управляемого-исполнителя) перед подтверждением сверьте выведенный отпечаток с отпечатком ожидающего устройства на вашем Server. Затем попросите подключённый клиент выполнить `pwd` на этом устройстве и проверьте возвращённый каталог.

## 3. Подключите свой ИИ

Для пользовательских MCP-приложений ChatGPT или пользовательских коннекторов Claude добавьте публичный HTTPS-адрес вашего Server, оканчивающийся на `/mcp`, войдите и проверьте список инструментов. Политика рабочего пространства может требовать участия администратора. Для Action в Custom GPT в ChatGPT вместо этого импортируется `https://<your-server>/actions/openapi.yaml`. См. документацию [OpenAI](https://help.openai.com/en/articles/12584461-connecting-custom-mcp-servers-in-chatgpt) и [Anthropic](https://support.claude.com/en/articles/11175166-get-started-with-custom-connectors-using-remote-mcp).

Если MCP-клиент поддерживается локально, достаточно один раз зарегистрировать Server:

```bash
bezhands connect-mcp
```

Для остальных клиентов выберите адаптер:

- **Claude Desktop и другие MCP-клиенты** → [Настройка MCP-клиента](./ADAPTERS.md#1-mcp-клиент)
- **DeepSeek / Z.ai / Qwen / Алиса** (бесплатные веб-чаты) → [Расширение для браузера](./ADAPTERS.md#2-расширение-для-браузера)
- **ChatGPT Custom GPT / Open WebUI** → [OpenAI Action](./ADAPTERS.md#3-openai-action)

## 4. Выполните первую команду

Попросите свой ИИ обычными словами:

- «покажи статус nginx на node-01»
- «поставь docker на vps-prod»
- "Why is OpenChamber returning 503? Check the logs."
- «запусти codex чтобы пофиксить баг в этом репо»

ИИ обращается к Server, Server направляет запрос агенту, агент выполняет команду
и возвращает настоящий вывод. ИИ читает его и отвечает вам.

Если вы настраиваете Custom GPT, импортируйте URL сгенерированной схемы из
раздела Actions в [Адаптерах](./ADAPTERS.md#3-openai-action) и там выберите
Bearer или OAuth. Никогда не вставляйте в GPT внутренние секреты сервиса.

## Показать URL для подключения

После настройки выведите текущий публичный URL Server, режим туннеля, MCP-эндпоинты и схемы Custom GPT Action:

```bash
sudo bezhands urls
```

Полезные варианты:

```bash
sudo bezhands urls --all   # включить все зарегистрированные MCP-серверы
sudo bezhands urls --json  # машиночитаемый вывод
```

## Что дальше

- [Архитектура](./ARCHITECTURE.md) — как всё устроено
- [Конфигурация](./CONFIGURATION.md) — переменные окружения, аутентификация, OAuth
- [Безопасность](./SECURITY_DOCS.md) — защита в продакшене
- [Веб-панель](./HUB.md#веб-панель-admin) — управление из браузера

Дополнительно:

- [Ретранслятор MCP Proxy Relay](./MCP_PROXY_RELAY.md)
- [Вебхуки](../WEBHOOKS.md)

## Решение проблем

**Агент не появляется в `/admin`**
- Убедитесь, что `HUB_URL` задан и доступен с машины агента
- Повторите шаг подключения агента со страницы подключения Server
- Посмотрите логи агента: `journalctl --user -u shellmcp -n 50`

**`/mcp` возвращает 401**
- Пройдите OAuth-подключение, начиная с URL Server; `/mcp` принимает
  MCP-подключения с ограниченной областью доступа, а не скопированные служебные
  учётные данные. Для управляемого развёртывания это
  `https://mcp.bezrabotnyi.com`. См. [Конфигурация → OAuth](./CONFIGURATION.md#oauth).
- Если подключение создано до того, как в Server появилась поддержка refresh,
  переподключитесь один раз, чтобы получить refresh-токен `offline_access`.
  Существующим сессиям его задним числом не выдать.

**После изменений на Server ChatGPT/Codex всё ещё использует старые OAuth-метаданные**
- Обновление Actions или инструментов не обязательно заменяет OAuth-метаданные,
  сохранённые в клиентском приложении.
- Удалите и создайте приложение ChatGPT заново (или отключите и пересоздайте
  MCP-подключение в Codex), затем повторно авторизуйте канонический эндпоинт с
  `gptadmin.read gptadmin.exec offline_access`.

**Не появляются кнопки расширения браузера**
- Обновите страницу
- Убедитесь, что скрипт включён в Tampermonkey/Userscripts
- На некоторых сайтах автовставка не срабатывает — промпт уже в буфере обмена, вставьте вручную

**Не проходит тест действия в Custom GPT**
- Проверьте, что URL в `servers.url` соответствует вашему Server
- Снова откройте страницу подключения Server и пройдите OAuth-авторизацию для
  клиента Custom GPT. Если метаданные OAuth изменились, пересоздайте
  приложение или подключение: одного обновления Actions может быть недостаточно,
  старые метаданные останутся.
