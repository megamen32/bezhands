# BezHands

[English](README.md) · [简体中文](README.zh.md)

Дайте AI-помощнику запускать разрешённые команды на ваших устройствах и получать результат прямо в ответ.

![Вымышленная рабочая сцена: запрос AI проходит через хаб BezHands к клиенту и возвращается с результатом; данные придуманы](docs/assets/readme-workbench.svg)

## Установка

Linux или macOS:

```sh
curl -fsSL https://became.bezrabotnyi.com/install.sh | bash
```

Windows PowerShell:

```powershell
iwr -UseBasicParsing https://became.bezrabotnyi.com/install_win.ps1 | iex
```

Установщик настроит BezHands Full. Следуйте подсказкам; после настройки подключите MCP-клиент к напечатанному адресу сервера с `/mcp` и войдите. Попросите выполнить `pwd` на одобренном клиенте — так вы получите первый результат.

Старые подключения действуют, пока владелец явно не сменит или не удалит их.

## Для продвинутых

- [Начало работы: настройка и подключение AI-клиента](docs/GETTING_STARTED.md)
- [Свой сервер и подключение клиентов](docs/ADAPTERS.md)
- [Восстановление и поведение при сбоях](docs/OFFLINE_RECOVERY.md)
- [Права подключений и смена ключей](docs/CONNECTION_RIGHTS.md)
- [Замер памяти](docs/README_MEMORY.md)
- [Релизы](https://github.com/megamen32/bezhands/releases) · [Варианты установки и запасной путь через GitHub](docs/INSTALL_PATHS.md) · [DMG для macOS и checksum](docs/INSTALL_PATHS.md#macos-full-dmg)
- [Архитектура и компоненты](docs/ECOSYSTEM.md) · [заметки о безопасности](docs/SECURITY_DOCS.md)
