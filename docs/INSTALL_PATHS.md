# Install Paths

Where BezHands lives on each OS, in user-mode and system-mode.

## Modes

The installer auto-detects the mode:

- **user-mode** (default) — installs into the user's home dir, runs as a user
  service. No sudo/Administrator needed.
- **system-mode** — installs system-wide, runs as root/system. Use only when
  you need privileged operations (binding to port 80, managing system services
  for other users, etc.).

## Paths by OS

### Linux

| | user-mode | system-mode |
|---|-----------|-------------|
| Binary | `~/.local/share/gptadmin/` | `/opt/gptadmin/` |
| Config | `~/.config/gptadmin/` | `/etc/gptadmin/` |
| Service | `systemctl --user` | `systemctl` (systemd unit) |
| CLI | `~/.local/bin/bezhands` | `/usr/local/bin/bezhands` |

### macOS

| | user-mode | system-mode |
|---|-----------|-------------|
| Binary | `~/.local/share/gptadmin/` | `/opt/gptadmin/` |
| Config | `~/.config/gptadmin/` | `/etc/gptadmin/` |
| Service | LaunchAgents (`~/Library/LaunchAgents/`) | LaunchDaemons (`/Library/LaunchDaemons/`) |
| CLI | `~/.local/bin/bezhands` | `/usr/local/bin/bezhands` |

Native **full** uses `~/Library/Application Support/GPTAdmin/Node` and the
`com.gptadmin.node` LaunchAgent. On this Mac, `bezhands status` reports full,
and `bezhands setup --role client` and the client bootstrap refuse a standalone
client. Full installation, update and network admission use their existing paths;
the standalone-client guard does not apply to them.
For a root-owned standalone client, status prints the administrator command to
stop its LaunchDaemon and set aside its plist without deleting client data.

Full can [archive a compatible user-mode client](components/NODE.md#full-и-отдельный-клиент-на-macos).
The private `legacy-client-*` directory under the full installation contains
the original client files and `restore.sh`. Keep that directory while the old
GrepMesh LaunchAgent is in use: its original wrapper, binary and config paths
refer to the backup.

### Windows

| | user-mode | system-mode |
|---|-----------|-------------|
| Binary | `%LOCALAPPDATA%\gptadmin\` | `C:\Program Files\gptadmin\` |
| Config | `%LOCALAPPDATA%\gptadmin\config\` | `C:\ProgramData\gptadmin\` |
| Service | Scheduled Task (on user logon) | Windows Service (Administrator) |
| CLI | `%LOCALAPPDATA%\gptadmin\gptadmin.exe` | `C:\Program Files\gptadmin\gptadmin.exe` |

## Install commands

```bash
# Linux / macOS — user-mode (default)
curl -s https://raw.githubusercontent.com/megamen32/bezhands/main/deploy/install.sh | bash

# Linux / macOS — system-mode (when you need root)
curl -s https://raw.githubusercontent.com/megamen32/bezhands/main/deploy/install.sh | sudo bash
```

```powershell
# Windows — user-mode (no Administrator)
iwr -UseBasicParsing https://became.bezrabotnyi.com/install_win.ps1 | ForEach-Object { [Text.Encoding]::UTF8.GetString($_.RawContentStream.ToArray()).TrimStart([char]0xFEFF) } | iex
```

### Give an existing client root rights

A client that already runs in user-mode becomes the system one with a single
command. The person who uses that client runs it and types the sudo password
once:

```bash
curl -s https://raw.githubusercontent.com/megamen32/bezhands/main/deploy/install.sh | sudo GPTADMIN_INSTALL_ROLE=client bash
```

The machine keeps its name, its key and its server, so nobody approves it again.
Ordinary commands and child servers keep the rights of that person. The old
client is switched off and its files stay. If the new client does not keep
running, the old one is started again. A user-mode Full install is not converted.

## What the installer does

1. Asks «Что установить: Full или Client?» before the first download; a non-interactive install takes `GPTADMIN_INSTALL_ROLE=full` or `client`. On Linux no Python is needed: the role bundle carries the native `bezhands` program
2. Downloads the role bundle, checks its SHA-256 and takes `bin/bezhands`
3. Full: standalone Server or an existing network, and whether the Server must be reachable from the Internet (default: no, routes and mesh stay as they are); Client: the Server address or a one-time install link. The summary shows role, scope, address and reachability before «Установить?»
4. Writes service units and starts them; on a failure it shows the missing step and rolls back
5. Prints your **Server URL** and the `/connect` onboarding URL. Internal agent
   credentials are stored node-side and are never printed for copy/paste. The
   managed shared connector uses `https://mcp.bezrabotnyi.com/mcp`; a separate
   installation registers its own stable public Server URL.

## Uninstall

```bash
bezhands uninstall
```

Removes binaries, configs, and service units. Backups created via
`file_backup` are preserved in `~/.gptadmin/file-backups/` (or
`/var/lib/gptadmin/file-backups/` in system-mode).

## See also

- [Getting Started](./GETTING_STARTED.md)
- [Configuration](./CONFIGURATION.md)
- [Server](./HUB.md)
