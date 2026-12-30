# BezHands

[English](README.md) · [Русский](README.ru.md)

让 AI 助手在你自己的设备上运行获准的命令，并把结果带回对话。

![虚构的工作场景：AI 请求经过 BezHands Hub 到达 Client，再带着结果返回；示例数据均为虚构](docs/assets/readme-workbench.svg)

## 安装

Linux 或 macOS：

```sh
curl -fsSL https://became.bezrabotnyi.com/install.sh | bash
```

Windows PowerShell：

```powershell
iwr -UseBasicParsing https://became.bezrabotnyi.com/install_win.ps1 | iex
```

安装程序会配置 BezHands Full。按提示完成设置，然后将 MCP 客户端连接到安装程序显示的、以 `/mcp` 结尾的 Server 地址并登录。让它在已批准的 Client 上运行 `pwd`，即可看到第一个结果。

旧连接会一直有效，直到所有者明确轮换或移除它们。

## 进阶

- [从这里开始：设置并连接 AI 客户端](docs/GETTING_STARTED.md)
- [自建 Server 并连接 Client](docs/ADAPTERS.md)
- [恢复与故障时的行为](docs/OFFLINE_RECOVERY.md)
- [连接权限与更换密钥](docs/CONNECTION_RIGHTS.md)
- [内存实测](docs/README_MEMORY.md)
- [发布版本](https://github.com/megamen32/bezhands/releases) · [安装方式与 GitHub 备用方法](docs/INSTALL_PATHS.md) · [macOS DMG 与校验和](docs/INSTALL_PATHS.md#macos-full-dmg)
- [架构与组件](docs/ECOSYSTEM.md) · [安全说明](docs/SECURITY_DOCS.md)
