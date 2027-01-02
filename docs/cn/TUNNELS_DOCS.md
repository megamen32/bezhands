# 隧道

如果没有自己的域名，可在 `bezhands setup` 中选择 **FRP** 获取公网 HTTPS 地址。静默安装默认使用 FRP，不会默认使用 `cloudflared` 或 `ngrok`。如果只有本机客户端需要连接，请指定 `--tunnel none`。

运行 `bezhands status` 查看 Server 地址。如果无法访问，请检查 `bezhands tunnel status` 和 `bezhands tunnel logs`。独立部署时，在 Server 的公网地址后添加 `/mcp`。对于共享的 ChatGPT/Codex 连接，即使 FRP 地址发生变化，也请继续使用 `https://mcp.bezrabotnyi.com/mcp`。

## 不依赖项目中继的临时无域名试用

现有 Full 安装程序也支持 **Cloudflare Quick Tunnel**。在全新的临时 Linux 或 macOS 机器上，使用下面的显式选项，不使用托管 FRP。Linux 的交互式菜单目前不显示 Quick Tunnel；macOS 菜单提供该选项。独立试用时，请勿接受默认 FRP。

```bash
curl -fsSL https://became.bezrabotnyi.com/install.sh | GPTADMIN_INSTALL_SILENT=1 GPTADMIN_INSTALL_MODE=user GPTADMIN_INSTALL_ROLE=full GPTADMIN_SETUP_TUNNEL=cloudflare bash
```

这是现有安装程序和 CLI 的用法（`bezhands setup --silent --role full --tunnel cloudflare`），并不表示已验证发布版 Full 的完整流程。使用 `bezhands status` 或 `bezhands urls --json` 查看地址；试用地址必须是公开的 HTTPS `*.trycloudflare.com` 地址。为自己的 MCP 客户端添加 `/mcp`。请勿改用共享连接器或托管 FRP；若地址不可用或无法连接，请记录问题。

公开 TLS 在 Cloudflare 终止，随后通过 HTTP 转发至本地 hub。因此 Cloudflare 可以读取流量，包括密码、Bearer 令牌、MCP 参数和结果。知道临时地址的任何人都能访问 hub 的认证入口。仅使用测试数据和一次性凭据。[Cloudflare Quick Tunnel 文档](https://developers.cloudflare.com/tunnel/get-started/quick-tunnels/) 说明：重启后主机名会变化，不提供可用性保证，不支持 Server-Sent Events（SSE）。该地址仅供试用；永久方案是自己的域名和受信任的 TLS（见下文）。

发布版 Full 的独立验收尚未完成，仍需验证 HTTPS、OAuth、MCP、命令、子 MCP、撤销访问和卸载。参见[新用户验收清单](../STRANGER_INSTALL_ACCEPTANCE.md)。

## 谁能读取 Web MCP 流量？

使用托管 FRP 服务时，客户端的 TLS 连接在服务商的公网 HTTPS 代理处终止。FRP 客户端与中继服务器另建一条 TLS 连接，并通过 HTTP 将请求转发给本机的 Server。这两条加密连接并不提供从客户端到 Server 的端到端加密。

客户端、HTTPS 代理运营方和 Server 都能读取普通 MCP 请求和响应，包括授权请求头、工具参数和执行结果。提供隧道本身不会赋予运营方任何 Server 角色。

## 在自己的服务器上终止 TLS

如果不希望第三方 HTTPS 代理读取 Web MCP 内容，请将域名直接指向自己控制的服务器。在该服务器上为反向代理配置有效证书，通过 HTTP 将请求转发到 `127.0.0.1` 上的 Server 监听端口。安装时选择**手动配置**，输入公网 HTTPS 地址，例如 `https://hub.example.com`。此时自己的代理和 Server 都能读取流量。仅使用自有域名并不会改变 TLS 的终止位置。

## HPKE 直连是独立模式

对于已配对的节点，Mesh SDK 的 `PrivateStdio` 和 `GrantPrivateDirect` 使用单独固定的对端密钥，在调用方与接收方之间加密 MCP 消息。中继可以看到路由元数据，但无法读取加密的消息内容。Web MCP 客户端通过 HTTPS 地址连接时不会自动启用此模式。

另请参阅：[入门指南](./GETTING_STARTED.md)和[安全性](./SECURITY_DOCS.md)。
