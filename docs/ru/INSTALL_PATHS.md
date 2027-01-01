# Пути установки

Где располагается BezHands в каждой ОС — в пользовательском и системном режимах.

## Режимы

Установщик определяет режим автоматически:

- **user-mode** (по умолчанию) — ставится в домашний каталог пользователя и
  работает как пользовательская служба. sudo и права администратора не нужны.
- **system-mode** — ставится в систему целиком и работает от root/system.
  Используйте только для привилегированных операций (занять порт 80, управлять
  системными службами для других пользователей и т. п.).

## Пути по операционным системам

### Linux

| | user-mode | system-mode |
|---|-----------|-------------|
| Бинарники | `~/.local/share/gptadmin/` | `/opt/gptadmin/` |
| Конфигурация | `~/.config/gptadmin/` | `/etc/gptadmin/` |
| Служба | `systemctl --user` | `systemctl` (юнит systemd) |
| CLI | `~/.local/bin/bezhands` | `/usr/local/bin/bezhands` |

### macOS

| | user-mode | system-mode |
|---|-----------|-------------|
| Бинарники | `~/.local/share/gptadmin/` | `/opt/gptadmin/` |
| Конфигурация | `~/.config/gptadmin/` | `/etc/gptadmin/` |
| Служба | LaunchAgents (`~/Library/LaunchAgents/`) | LaunchDaemons (`/Library/LaunchDaemons/`) |
| CLI | `~/.local/bin/bezhands` | `/usr/local/bin/bezhands` |

### Windows

| | user-mode | system-mode |
|---|-----------|-------------|
| Бинарники | `%LOCALAPPDATA%\gptadmin\` | `C:\Program Files\gptadmin\` |
| Конфигурация | `%LOCALAPPDATA%\gptadmin\config\` | `C:\ProgramData\gptadmin\` |
| Служба | Scheduled Task (при входе пользователя) | Служба Windows (нужен администратор) |
| CLI | `%LOCALAPPDATA%\gptadmin\gptadmin.exe` | `C:\Program Files\gptadmin\gptadmin.exe` |

## Команды установки

```bash
# Linux / macOS — user-mode (по умолчанию)
curl -s https://raw.githubusercontent.com/megamen32/bezhands/main/deploy/install.sh | bash

# Linux / macOS — system-mode (когда нужен root)
curl -s https://raw.githubusercontent.com/megamen32/bezhands/main/deploy/install.sh | sudo bash
```

```powershell
# Windows — user-mode (без администратора)
iwr -UseBasicParsing https://became.bezrabotnyi.com/install_win.ps1 | ForEach-Object { [Text.Encoding]::UTF8.GetString($_.RawContentStream.ToArray()).TrimStart([char]0xFEFF) } | iex
```

### Дать права root уже установленному клиенту

Клиент, который работает в user-mode, становится системным одной командой. Её
запускает тот, у кого он стоит, и один раз вводит пароль sudo:

```bash
curl -s https://raw.githubusercontent.com/megamen32/bezhands/main/deploy/install.sh | sudo GPTADMIN_INSTALL_ROLE=client bash
```

Имя машины, ключ и сервер остаются прежними, одобрять её заново не нужно.
Обычные команды и дочерние серверы работают с правами этого человека. Старый
клиент выключается, его файлы остаются. Если новый не удержался в работе, старый
запускается снова. Full в user-mode так не переносится.

## Что делает установщик

1. Скачивает CLI (`gptadmin.py`) и пакеты
2. Запускает `bezhands setup --user` (или `--system`) — интерактивный мастер
3. Вы выбираете, что установить: Server и агент, только Server или только агент
4. Вы выбираете туннель: автоматический (FRP/Cloudflare) или свой домен
5. Записывает служебные юниты и запускает их
6. Выводит **URL Server** и URL подключения `/connect`. Внутренние учётные
   данные агентов хранятся на узле и никогда не выводятся для копирования.
   Управляемый общий коннектор использует `https://mcp.bezrabotnyi.com/mcp`;
   отдельная установка регистрирует собственный постоянный публичный URL Server.

## Удаление

```bash
bezhands uninstall
```

Удаляются бинарники, конфигурация и служебные юниты. Резервные копии, созданные
через `file_backup`, остаются в `~/.gptadmin/file-backups/` (или в
`/var/lib/gptadmin/file-backups/` в system-mode).

## См. также

- [Начало работы](./GETTING_STARTED.md)
- [Конфигурация](./CONFIGURATION.md)
- [Server](./HUB.md)
