# Tunnels

For a public HTTPS address without your own domain, choose **FRP** in `bezhands setup`. Silent setup defaults to FRP. Neither `cloudflared` nor `ngrok` is the default. For local clients only, choose `--tunnel none`.

Run `bezhands status` to find the Server URL. If it is unreachable, check `bezhands tunnel status` and `bezhands tunnel logs`. For a standalone Server, append `/mcp` to its public origin. For the shared ChatGPT/Codex connector, keep `https://mcp.bezrabotnyi.com/mcp` even when the underlying FRP address changes.

## Temporary no-domain trial without the project relay

The existing Full installer also supports **Cloudflare Quick Tunnel**. For a fresh disposable Linux or macOS machine, the explicit installer options below select that mode instead of hosted FRP. Linux's interactive menu currently does not list Quick Tunnel; macOS lists it as a choice. Do not accept the default FRP option if you want to test independently of the project relay.

```bash
curl -fsSL https://became.bezrabotnyi.com/install.sh | GPTADMIN_INSTALL_SILENT=1 GPTADMIN_INSTALL_MODE=user GPTADMIN_INSTALL_ROLE=full GPTADMIN_SETUP_TUNNEL=cloudflare bash
```

This is the existing installer/CLI contract (`bezhands setup --silent --role full --tunnel cloudflare`), not a claim that the published Full journey is verified. Check the address shown by `bezhands status` or `bezhands urls --json`; for the trial it must be a public HTTPS `*.trycloudflare.com` origin. Append `/mcp` for your own MCP client. Do not fall back to the shared connector or hosted FRP for this trial. If you cannot find the address or connect, record the problem instead.

Cloudflare terminates the public TLS connection and forwards HTTP to the local hub; Cloudflare can therefore read the traffic, including passwords, bearer tokens, MCP arguments and results. Anyone who knows the temporary URL can reach the hub's authentication boundary. Use only synthetic data and disposable credentials. [Cloudflare's Quick Tunnel documentation](https://developers.cloudflare.com/tunnel/get-started/quick-tunnels/) explains that the hostname changes on restart, there is no uptime guarantee, and Server-Sent Events (SSE) are unsupported. This is a trial route, not a production or stable hostname. The permanent option is your own domain with trusted TLS (below).

The independent published-Full acceptance is still open: HTTPS, OAuth, MCP transport, command, child MCP, revocation and cleanup must all be proved. See the [newcomer acceptance checklist](./STRANGER_INSTALL_ACCEPTANCE.md).

## Who can read web MCP traffic?

With hosted FRP, the client's TLS connection ends at the provider's public HTTPS proxy. The FRP client uses a separate TLS connection to the relay and forwards HTTP to the local Server. These two encrypted connections do not give the client end-to-end encryption to the Server.

The client, the operator of the HTTPS proxy and the Server can read ordinary MCP requests and responses, including authorization headers, tool arguments and results. Providing the tunnel does not itself grant a Server role.

## Terminate TLS on your own server

To keep web MCP content off a third-party proxy, point your domain directly at a server you control. Configure a reverse proxy there with a valid certificate and forward requests to the Server over loopback HTTP on its configured port. In setup, choose **manual** and enter the public HTTPS URL, for example `https://hub.example.com`. The proxy and Server can both read the traffic. A custom domain alone does not change who terminates TLS.

## Direct HPKE is a separate mode

For paired peers, the Mesh SDK's `PrivateStdio` and `GrantPrivateDirect` use separately pinned keys to encrypt MCP messages between the caller and receiver. Relays can see routing metadata but cannot read the encrypted payload. Connecting a web MCP client to an HTTPS URL does not enable this mode.

See [Getting started](./GETTING_STARTED.md), [Security](./SECURITY_DOCS.md) and [Ingress adapters](./INGRESS_ADAPTERS.md).
