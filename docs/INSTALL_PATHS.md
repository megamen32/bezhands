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
iwr -UseBasicParsing https://became.bezrabotnyi.com/install_win.ps1 | iex
```

To install only the client on a fresh machine, see [Install an agent on a target machine](GETTING_STARTED.md#2-install-an-agent-on-a-target-machine).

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

1. Downloads the CLI (`gptadmin.py`) and packages
2. Runs `bezhands setup --user` (or `--system`) — an interactive wizard
3. You pick what to install: hub + agent, hub only, or agent only
4. You pick a tunnel: auto-tunnel (FRP/Cloudflare) or your own domain
5. Writes service units and starts them
6. Prints your **Server URL** and the `/connect` onboarding URL. Internal agent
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

## macOS Full DMG

The hosted Full DMG and its published SHA-256 are available here:

- [Download BezHands Full for macOS](https://became.bezrabotnyi.com/download/macos/bezhands-macos.dmg)
- [DMG SHA-256](https://became.bezrabotnyi.com/download/macos/bezhands-macos.dmg.sha256)

The macOS package is not Developer ID signed or notarized. See [Client package notes](SHELLMCP.md#safely-update-client-on-macos-apple-silicon-or-intel) for the release artifact checks performed for Client packages; those checks are not a macOS publisher signature.
