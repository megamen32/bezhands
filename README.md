# BezHands

[Русский](README.ru.md) · [简体中文](README.zh.md)

Give your AI assistant a way to run approved commands on your own machines—and get the result back in the conversation.

![Fictional workbench: an AI request passes through BezHands Hub to a Client and returns a result; all sample data is invented](docs/assets/readme-workbench.svg)

## Install

Linux or macOS:

```sh
curl -fsSL https://became.bezrabotnyi.com/install.sh | bash
```

Windows PowerShell:

```powershell
iwr -UseBasicParsing https://became.bezrabotnyi.com/install_win.ps1 | iex
```

The installer sets up BezHands Full. Follow its prompts; when setup finishes, connect an MCP client to the printed Server address ending in `/mcp` and sign in. Ask it to run `pwd` on the approved Client to see your first result from your own machine.

Legacy connections stay valid until their owner explicitly rotates or removes them.

## Advanced

- [Start here: setup and connect an AI client](docs/GETTING_STARTED.md)
- [Run your own Server and connect Clients](docs/ADAPTERS.md)
- [Recovery and outage behavior](docs/OFFLINE_RECOVERY.md)
- [Connection rights and key changes](docs/CONNECTION_RIGHTS.md)
- [Measured memory](docs/README_MEMORY.md)
- [Releases](https://github.com/megamen32/bezhands/releases) · [Install options and GitHub fallback](docs/INSTALL_PATHS.md) · [macOS DMG and checksum](docs/INSTALL_PATHS.md#macos-full-dmg)
- [Architecture and components](docs/ECOSYSTEM.md) · [Security notes](docs/SECURITY_DOCS.md)
