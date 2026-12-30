# BezHands Node (ранее GPTAdmin Node)

**Назначение:** одна единица развёртывания совмещает Server (Hub) и Client (Shell MCP), принимает разрешённые запросы и исполняет локальную работу; несколько Node могут образовать одноранговую сеть. Это не третья роль и не синоним одного только Server.

**Исходник:** [публичный GPTAdmin](https://github.com/megamen32/gptadmin_opensource), [точка входа](../../go-hub/cmd/gptadmin-node/main.go), [связка runtime](../../go-hub/internal/node/node.go), [архитектура Node](../UNIFIED_NODE_ARCHITECTURE.md), [ordered mesh](../ORDERED_MESH.md). Исторические статусы в архитектурной заметке сохраняются как датированные, а не как обещание текущего развёртывания.

**Интеграция:** Hub проверяет полномочия и цель; локальный исполнитель зарегистрирован с собственной идентичностью и credential. Peer topology, управление и ordered writer — разные понятия. В состав ordered-пакета могут входить `meshd`, `mesh-node`, `mesh-roster`; единый Node и эти процессы не один бинарник.

**Проверка и совместимость:** `tests/e2e/node/ordered_mesh.py` проверяет реальный путь и восстановление для заданного комплекта бинарников; сборка не является доказательством работы установленного сервиса. Смешанные версии не следует считать совместимыми без admission-теста: [матрица](VERSIONS.md). При изменении границы Hub/Shell, peer routing или состава пакета обновить Node, связанные карточки и сквозной тест.


## macOS full and an existing client

A native full on macOS replaces an older separate client only in the same user
account. The client's \`HUB_URL\` must match full's \`GPTADMIN_NODE_SEED\` or
\`PUBLIC_ORIGIN\`, full must be connected and accepting commands, and both
\`shellmcp-workers\` and \`shellmcp-sequence-workers\` must be empty. A blocked
retirement leaves the client alone, logs its reason once, and checks again.

Full adds missing child MCP definitions before stopping the old ShellMCP,
duplicate hub, and their updater. It keeps existing definitions with the same
ref and endpoint or command. If a ref conflicts, a child still depends on the
old installation paths, or its protected credential is missing in full, the
client stays in place and the log identifies the child to fix. Secrets are not
copied between stores. Check the log after configuring the missing child or
credential in full.

Full rechecks readiness after stopping the old services and moves the legacy
LaunchAgent plists and data into one owner-only backup with \`restore.sh\`. The
existing GrepMesh LaunchAgent stays registered and keeps its original executable
and configuration paths (which point into the backup). If a retirement step
fails, full restores the files, registry and previously loaded jobs. If recovery
itself fails, it keeps the backup and logs how to continue with \`restore.sh\`.
Running that script explicitly restores the standalone client without rolling
back subsequent changes to the full MCP registry. It leaves a
\`.bezhands-keep-client\` marker in the restored client configuration; remove that
marker only when you want full to attempt retirement again.

A root-owned LaunchDaemon is never changed by full; use the explicit command
shown by \`bezhands status\` to disable and stop it, and set its plist aside. The command keeps its data
and does not stop GrepMesh.
