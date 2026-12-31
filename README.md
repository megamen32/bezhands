# BezHands

[Русский](README.ru.md) · [简体中文](README.zh.md)

Give your AI assistant a way to run approved commands on your own machines and bring the results back into the chat.

![A fictional AI chat: BezHands runs pwd on Paper Moon and the assistant reports the working folder](docs/assets/readme-chat-en.svg)

## Install

Linux or macOS:

```sh
curl -fsSL https://became.bezrabotnyi.com/install.sh | bash
```

Windows PowerShell:

```powershell
iwr -UseBasicParsing https://became.bezrabotnyi.com/install_win.ps1 | iex
```

1. Follow the BezHands Full installer’s prompts. Connect your AI’s MCP client to the hub URL it prints, ending in `/mcp`, and sign in.
2. Ask your AI to run `pwd` on an approved machine. It should report the working folder in the chat.

## Advanced

- [Run your own hub and add a machine](docs/GETTING_STARTED.md)
- [Connect an AI client](docs/ADAPTERS.md)
- [Troubleshoot outages and recover](docs/OFFLINE_RECOVERY.md)
- [Connection permissions](docs/CONNECTION_RIGHTS.md)
- [Legacy keys stay valid until their owner explicitly rotates or removes them](docs/CONFIGURATION.md#legacy-bearer-migration)
- [Measured memory use](docs/README_MEMORY.md)
- [Install just the client or use the GitHub fallback](docs/INSTALL_PATHS.md#install-commands)
- [macOS DMG and checksum](docs/INSTALL_PATHS.md#macos-full-dmg)
- [Architecture and components](docs/ECOSYSTEM.md) · [Security notes](docs/SECURITY_DOCS.md)
- [Releases](https://github.com/megamen32/bezhands/releases)
