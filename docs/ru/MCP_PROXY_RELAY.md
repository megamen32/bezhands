# BezHands как защищённый MCP-прокси и ретранслятор

BezHands может открыть каждый зарегистрированный MCP-сервер через два публичных слоя совместимости с аутентификацией:

1. **MCP-совместимый эндпоинт** для MCP-клиентов: Claude Desktop, Codex, OpenCode, инструментов вроде Cursor и любых клиентов, умеющих MCP поверх HTTP.
2. **Эндпоинт OpenAPI Action** для Custom GPT в ChatGPT и других клиентов OpenAPI Actions.

Настоящие MCP-серверы можно оставить на частных машинах, за NAT, за stdio или за внутренним туннелем, а внешним ИИ-клиентам дать одну HTTPS-точку входа с аутентификацией BezHands, журналом аудита, маршрутизацией, очередями и обработкой вывода.

`network-proxy` и `webhooks` — отдельные виртуальные MCP-возможности. По умолчанию они выключены и появляются только после того, как оператор их включит.

## Зачем ставить BezHands на входе

- Один публичный HTTPS-эндпоинт вместо множества выставленных наружу MCP-серверов.
- Защита bearer/OAuth на шлюзе.
- Стабильные URL и slug для каждого сервера.
- Работает со stdio MCP, удалёнными MCP, shell-коннекторами и внутренними инструментами BezHands (hub).
- Схемы OpenAPI генерируются из ответа `tools/list` вышестоящего MCP-сервера, поэтому схема Action соответствует реальному набору инструментов.
- Вызовы проксируются только на выбранный MCP-сервер: Custom GPT может видеть только OpenMemory, только FileShare или любой другой один сервер, не видя всего ретранслятора BezHands.

## Необязательные виртуальные MCP

| Возможность | По умолчанию | Что даёт | Включить | Проверить | Использовать |
|-----------|---------|-------|--------|-------|-----|
| `network-proxy` | выключено | ограниченные инструменты Network Tunnel: `network_proxy_request`, `network_proxy_approve`, `network_proxy_issue`, `network_proxy_open`, `network_proxy_status`, `network_proxy_revoke` | `curl -X PUT -H "Authorization: Bearer <admin-credential>" -H 'Content-Type: application/json' https://<your-server>/admin/api/virtual-mcps/network-proxy -d '{"enabled":true}'` | `curl -H "Authorization: Bearer <admin-credential>" https://<your-server>/admin/api/virtual-mcps` | `https://<your-server>/server/network-proxy/mcp` · `https://<your-server>/server/network-proxy/actions/openapi.yaml` |
| `webhooks` | выключено | CRUD маршрутов вебхуков без раскрытия секретов и поиск заданий: `webhook_routes_list`, `webhook_route_create`, `webhook_route_replace`, `webhook_route_delete`, `webhook_job_get` | `curl -X PUT -H "Authorization: Bearer <admin-credential>" -H 'Content-Type: application/json' https://<your-server>/admin/api/virtual-mcps/webhooks -d '{"enabled":true}'` | `curl -H "Authorization: Bearer <admin-credential>" https://<your-server>/admin/api/virtual-mcps` | `https://<your-server>/server/webhooks/mcp` · `https://<your-server>/server/webhooks/actions/openapi.yaml` |

## Структура URL

Допустим, ваш Server опубликован по адресу:

```text
https://hub.example.com
```

Каждый зарегистрированный MCP-сервер получает slug. Он виден в `/admin` и в `GET /mcp-relay/servers` в поле `meta.public_mcp_slug`.

| Назначение | URL |
|---------|-----|
| MCP-совместимый эндпоинт | `https://hub.example.com/server/{slug}/mcp` |
| Карточка сервера / обнаружение | `https://hub.example.com/server/{slug}/card` |
| Состояние | `https://hub.example.com/server/{slug}/health` |
| Схема OpenAPI Action | `https://hub.example.com/server/{slug}/actions/openapi.yaml` |
| Схема OpenAPI Action в JSON | `https://hub.example.com/server/{slug}/actions/openapi.json` |
| Вызов инструмента через OpenAPI Action | `POST https://hub.example.com/server/{slug}/actions/tools/{tool_name}` |

Старый маршрут `/agent/{slug}/...` оставлен как алиас для совместимости, но новым клиентам следует использовать `/server/{slug}/...`.

## Пример: дать Custom GPT только OpenMemory

В редакторе GPT при импорте Action укажите этот URL схемы:

```text
https://hub.example.com/server/openmemory/actions/openapi.yaml
```

Настройте аутентификацию как API key / bearer-токен и укажите токен BezHands, который принимает ваш Server.

В сгенерированной схеме будут инструменты OpenMemory, например:

```text
openmemory_query
openmemory_store_project
openmemory_store
openmemory_list
```

Инструментов ретранслятора BezHands, таких как `call_mcp_tool`, там не будет, если выбран не внутренний сервер `hub`.

Прямой вызов Action выглядит так:

```bash
curl -fsS \
  -H 'Authorization: Bearer <GPTADMIN_TOKEN>' \
  -H 'Content-Type: application/json' \
  -d '{"query":"deployment notes","project_id":"gptadmin","k":3}' \
  https://hub.example.com/server/openmemory/actions/tools/openmemory_query
```

Формат ответа:

```json
{
  "server_id": "OpenMemory",
  "tool_name": "openmemory_query",
  "status": "completed",
  "response": {
    "content": [
      {"type": "text", "text": "..."}
    ]
  }
}
```

## Пример: подключить MCP-совместимый клиент

Если клиент сам говорит по MCP, используйте MCP URL конкретного сервера:

```text
https://hub.example.com/server/openmemory/mcp
```

Эндпоинт принимает стандартные методы MCP JSON-RPC, например:

```text
initialize
tools/list
tools/call
resources/list
resources/read
prompts/list
prompts/get
```

Для полного набора инструментов BezHands (hub) используйте:

```text
https://hub.example.com/server/hub/mcp
```

Для одного вышестоящего сервера используйте его slug:

```text
https://hub.example.com/server/fileshare/mcp
https://hub.example.com/server/chromedevtools-admin-node-100/mcp
https://hub.example.com/server/openmemory/mcp
```

## Как генерируются схемы

Когда клиент запрашивает:

```text
GET /server/{slug}/actions/openapi.yaml
```

BezHands находит по `{slug}` ровно один зарегистрированный MCP-сервер, вызывает `tools/list` и превращает каждое описание инструмента MCP в операцию OpenAPI `POST /server/{slug}/actions/tools/{tool_name}`. `inputSchema` из MCP становится схемой тела запроса OpenAPI.

Это значит:

- новый инструмент MCP автоматически появляется в схеме OpenAPI Action;
- удалённый инструмент пропадает из сгенерированной схемы;
- Custom GPT под отдельный сервер остаётся небольшим и узкоспециализированным;
- не нужно вручную поддерживать большие файлы OpenAPI;
- у включённых виртуальных MCP есть собственные схемы; стандартная `/actions/openapi.yaml` остаётся только ретрансляционной и не содержит `network-proxy` и `webhooks`.

## Замечания по безопасности

- Не выставляйте stdio MCP-серверы напрямую в интернет; ставьте перед ними BezHands.
- Для публичного Server используйте HTTPS.
- Используйте стойкие bearer/OAuth-учётные данные и заменяйте их, если они передавались в Custom GPT или MCP-клиент.
- Если GPT нужна только одна возможность, берите для Custom GPT схему OpenAPI отдельного сервера.
- Стандартная `/actions/openapi.yaml` предназначена для импорта в Custom GPT только ретранслятора; необязательные виртуальные MCP в неё не входят.
- `/server/hub/mcp` или BezHands Apps SDK используйте только тогда, когда клиенту действительно нужны все возможности ретранслятора и администрирования.

## См. также

- [Справочник по API](./API_REFERENCE.md)
- [Интеграции](./INTEGRATIONS.md)
- [Безопасность](./SECURITY_DOCS.md)
- [Server](./HUB.md)
