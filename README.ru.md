# BezHands

[English](README.md) · [简体中文](README.zh.md)

С BezHands ИИ-помощник может запускать разрешённые команды на ваших машинах и показывать результаты прямо в чате.

![Вымышленный чат: BezHands выполняет pwd на Paper Moon, а ИИ сообщает рабочую папку](docs/assets/readme-chat-ru.svg)

## Установка

Linux или macOS:

```sh
curl -fsSL https://became.bezrabotnyi.com/install.sh | bash
```

Windows PowerShell:

```powershell
iwr -UseBasicParsing https://became.bezrabotnyi.com/install_win.ps1 | iex
```

1. Следуйте подсказкам установщика BezHands Full. Подключите MCP-клиент вашего ИИ к адресу хаба с `/mcp`, который выведет установщик, и войдите.
2. Попросите ИИ выполнить `pwd` на одобренной машине. В чате появится путь к рабочей папке.

## Для продвинутых

- [Поднять свой хаб и добавить машину](docs/GETTING_STARTED.md)
- [Подключить ИИ-клиент](docs/ADAPTERS.md)
- [Что делать при сбоях](docs/OFFLINE_RECOVERY.md)
- [Права подключений](docs/CONNECTION_RIGHTS.md)
- [Старые ключи действуют, пока владелец сам их не заменит или не удалит](docs/CONFIGURATION.md#legacy-bearer-migration)
- [Замеры памяти](docs/README_MEMORY.md)
- [Установить только клиент или скачать с GitHub](docs/INSTALL_PATHS.md#install-commands)
- [Образ DMG для macOS и контрольная сумма](docs/INSTALL_PATHS.md#macos-full-dmg)
- [Архитектура и компоненты](docs/ECOSYSTEM.md) · [Настройки безопасности](docs/SECURITY_DOCS.md)
- [Релизы](https://github.com/megamen32/bezhands/releases)
