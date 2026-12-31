# BezHands

[English](README.md) · [Русский](README.ru.md)

用 BezHands，AI 助手就能在你自己的机器上运行获准的命令，并把结果发回对话。

![虚构的 AI 对话：BezHands 在 Paper Moon 上运行 pwd，助手回复工作目录](docs/assets/readme-chat-zh.svg)

## 安装

Linux 或 macOS：

```sh
curl -fsSL https://became.bezrabotnyi.com/install.sh | bash
```

Windows PowerShell：

```powershell
iwr -UseBasicParsing https://became.bezrabotnyi.com/install_win.ps1 | iex
```

1. 按 BezHands Full 安装程序的提示完成设置。把 AI 的 MCP 客户端连到安装程序给出的中心节点地址（以 `/mcp` 结尾），然后登录。
2. 请 AI 在已获准的机器上运行 `pwd`，它会在对话里告诉你当前的工作目录。

## 进阶

- [自建中心节点并添加机器](docs/GETTING_STARTED.md)
- [连接 AI 客户端](docs/ADAPTERS.md)
- [故障排查与恢复](docs/OFFLINE_RECOVERY.md)
- [连接权限](docs/CONNECTION_RIGHTS.md)
- [旧密钥会一直有效，直到所有者主动更换或删除它们](docs/CONFIGURATION.md#legacy-bearer-migration)
- [内存占用实测](docs/README_MEMORY.md)
- [仅安装客户端或从 GitHub 下载](docs/INSTALL_PATHS.md#install-commands)
- [macOS 的 DMG 安装包与校验和](docs/INSTALL_PATHS.md#macos-full-dmg)
- [架构与组件](docs/ECOSYSTEM.md) · [安全设置](docs/SECURITY_DOCS.md)
- [发布版本](https://github.com/megamen32/bezhands/releases)
