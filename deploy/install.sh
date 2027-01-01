#!/usr/bin/env bash
set -euo pipefail
# Read the locale name rather than requiring the locale to be installed.
case "${LC_ALL:-${LC_MESSAGES:-${LANG:-}}}" in
  [rR][uU]|[rR][uU][_.@-]*) _install_language=ru ;;
  *) _install_language=en ;;
esac
message(){ if [ "$_install_language" = ru ]; then printf '%s' "$2"; else printf '%s' "$1"; fi; }
say(){ message "$1" "$2"; printf '\n'; }
problem(){ say "ERROR: $1" "Ошибка: $2" >&2; }
err(){ problem "$1" "$2"; exit 1; }
# Validate explicit requests before reading the layout or replacing the CLI.
case "${GPTADMIN_INSTALL_ACTION:-}" in
  ""|update|setup|reinstall) ;;
  *) problem "Unknown GPTADMIN_INSTALL_ACTION (use update, setup or reinstall)" "Неизвестное значение GPTADMIN_INSTALL_ACTION: укажите update, setup или reinstall"; exit 2 ;;
esac

# GitHub is the canonical bootstrap and binary source.
_default_releases_url=https://github.com/megamen32/bezhands/releases/latest/download
RELEASES_URL=${RELEASES_URL:-$_default_releases_url}
_custom_cli=${CLI_URL:-}
CLI_URL=${CLI_URL:-https://raw.githubusercontent.com/megamen32/bezhands/main/cli.py}

case "${GPTADMIN_INSTALL_ROLE:-}" in
  full) export GPTADMIN_INSTALL_ROLE=node ;;
  client) export GPTADMIN_INSTALL_ROLE=executor ;;
  ""|node|executor) ;;
  *) problem "GPTADMIN_INSTALL_ROLE must be full or client" "В GPTADMIN_INSTALL_ROLE укажите full или client"; exit 2 ;;
esac

_os="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$_os" in
  darwin) GPTADMIN_PLATFORM=macos ;;
  linux) GPTADMIN_PLATFORM=ubuntu ;;
  *) GPTADMIN_PLATFORM="$_os" ;;
esac
_arch="$(uname -m)"
case "$_arch" in
  arm64|aarch64) GPTADMIN_ARCH=arm64 ;;
  x86_64|amd64) GPTADMIN_ARCH=x64 ;;
  *) GPTADMIN_ARCH="$_arch" ;;
esac

have(){ command -v "$1" >/dev/null 2>&1; }

# A native Full may install/update/join as Full. Reject only a separate
# client before any downloads or CLI replacement. A sudo invocation checks
# the invoking user's home for the native Full marker.
_mac_native_full=0
_mac_full_client_error(){ err "BezHands full (hub and client) is already installed on this Mac. You do not need a separate client. Run bezhands status to check." "На этом Mac уже установлен BezHands full (хаб и клиент). Отдельный клиент не нужен. Для проверки выполните bezhands status."; }
if [ "$_os" = darwin ]; then
  _full_home="${GPTADMIN_USER_HOME:-$HOME}"
  if [ -z "${GPTADMIN_USER_HOME:-}" ] && [ "$(id -u)" -eq 0 ] && [ -n "${SUDO_USER:-}" ]; then
    _full_home="$(dscl . -read "/Users/$SUDO_USER" NFSHomeDirectory 2>/dev/null | sed 's/^NFSHomeDirectory: //' || true)"
  fi
  if [ -n "$_full_home" ] && [ -f "$_full_home/Library/LaunchAgents/com.gptadmin.node.plist" ] &&
      [ -f "$_full_home/Library/Application Support/GPTAdmin/Node/node.env.json" ]; then
    _mac_native_full=1
    if [ "${GPTADMIN_INSTALL_ROLE:-}" = executor ]; then
      _mac_full_client_error
    fi
  fi
fi
# A device node may exist while nothing sits behind it (docker, cloud-init, agent shells).
tty_usable(){ [ -t 0 ] || { : </dev/tty; } 2>/dev/null; }

download_file(){
  local url="$1" dest="$2"
  if [ "${GPTADMIN_DOWNLOAD_QUIET:-}" = "1" ]; then
    curl -fsSL --retry 5 "$url" -o "$dest"
  else
    echo "  URL: $url"
    curl -fL --retry 5 "$url" -o "$dest" || return $?
    if [ -f "$dest" ]; then
      awk -v done_label="$(message Downloaded Скачано)" -v bytes="$(wc -c <"$dest")" -v path="$dest" 'BEGIN{printf "  %s: %.1f MiB -> %s\n", done_label, bytes / 1048576, path}'
    fi
  fi
}

if [ "$(id -u)" -eq 0 ] && [ "${GPTADMIN_INSTALL_MODE:-system}" != "user" ]; then
  INSTALL_MODE="system"
  INSTALL_DIR="${GPTADMIN_HOME:-/opt/gptadmin}"
  CLI_PATH="${GPTADMIN_CLI_PATH:-/usr/local/bin/bezhands}"
else
  INSTALL_MODE="user"
  export GPTADMIN_INSTALL_MODE=user
  if [ "$(id -u)" -eq 0 ] && [ -n "${SUDO_USER:-}" ] && [ "$SUDO_USER" != "root" ]; then
    if command -v getent >/dev/null 2>&1; then
      USER_HOME="$(getent passwd "$SUDO_USER" | cut -d: -f6)"
    else
      USER_HOME="$(eval echo ~"$SUDO_USER")"
    fi
  else
    USER_HOME="$HOME"
  fi
  INSTALL_DIR="${GPTADMIN_HOME:-$USER_HOME/.local/share/gptadmin}"
  CLI_PATH="${GPTADMIN_CLI_PATH:-$USER_HOME/.local/bin/bezhands}"
fi

CONFIG_DIR="${GPTADMIN_CONFIG_DIR:-}"
if [ -z "$CONFIG_DIR" ]; then
  if [ "$INSTALL_MODE" = "system" ]; then
    CONFIG_DIR="/etc/gptadmin"
  else
    CONFIG_DIR="$USER_HOME/.config/gptadmin"
  fi
fi
ENV_FILE="$CONFIG_DIR/gptadmin.env"
# Updating the old standalone installation is still a client operation,
# even if the caller omits its saved role (or names Full for an update).
if [ "$_mac_native_full" = 1 ] && [ -f "$ENV_FILE" ]; then
  _saved_role="$(sed -n 's/^GPTADMIN_INSTALL_ROLE=//p' "$ENV_FILE" | head -n 1)"
  if [ "$_saved_role" = executor ] || [ "$_saved_role" = client ] ||
      { [ -z "$_saved_role" ] && grep -qx 'INSTALL_SHELLMCP=true' "$ENV_FILE" && ! grep -qx 'INSTALL_HUB=true' "$ENV_FILE"; }; then
    case "${GPTADMIN_INSTALL_ACTION:-}:${GPTADMIN_INSTALL_ROLE:-}" in
      setup:node) ;; # Explicit Full setup retains its existing route.
      *) _mac_full_client_error ;;
    esac
  fi
fi
EXISTING_INSTALL=0
if [ -f "$ENV_FILE" ] || [ -x "$INSTALL_DIR/bin/gptadmin-node" ] || [ -x "$INSTALL_DIR/bin/gptadmin_hub" ] || [ -x "$INSTALL_DIR/bin/shellmcp" ]; then
  EXISTING_INSTALL=1
fi

have curl || err "curl required" "Для установки нужен curl"

# The moving GitHub Latest may be a historical Node-only release. Keep every
# bootstrap layout on the same numeric selector before reading a matrix.
# $1: build of the installed Full on this host (0 when none). It moves to the
# next published release, not to the newest one: a release accepts only its
# predecessor. Leaves the release matrix in $TMP_DIR/matrix.json.
resolve_default_full_release() {
  local _repo=https://github.com/megamen32/bezhands _installed="${1:-0}" _required _feed _versions _newest _order _version _tag _page _name _p _a _e _ed
  _required="bezhands-checksums.txt bezhands-release-matrix.json bezhands-desktop-installers.json bezhands-setup.exe bezhands-setup.exe.sha256 bezhands-setup.exe.build.json"
  for _p in windows macos ubuntu android; do
    case "$_p" in windows) _e=zip ;; *) _e=tar.gz ;; esac
    for _a in x64 arm64; do
      for _ed in full client; do _required="$_required bezhands-$_p-$_a-$_ed.$_e"; done
    done
  done
  for _p in linux darwin; do
    for _a in amd64 arm64; do _required="$_required bezhands-full-$_p-$_a.tar.gz bezhands-full-$_p-$_a.tar.gz.sha256"; done
  done
  _feed="$(curl -fsSL --retry 5 --max-time 45 "$_repo/releases.atom")" || err "release feed unavailable: $_repo/releases.atom" "Лента выпусков недоступна: $_repo/releases.atom"
  case "$_feed" in *'<!doctype'*|*'<!DOCTYPE'*|*'<!entity'*|*'<!ENTITY'*) err "invalid release feed" "Некорректная лента выпусков" ;; esac
  _versions="$(printf '%s\n' "$_feed" | grep -o 'tag:github\.com,[0-9]*:Repository/[0-9]*/v[1-9][0-9]*' | sed 's#.*/v##' | sort -rn | uniq)"
  [ -n "$_versions" ] || err "no published full release was found" "Не найден опубликованный выпуск full"
  _newest=${_versions%%$'\n'*}
  _order=$_versions
  if [ "$_installed" -gt 0 ] 2>/dev/null; then
    _order="$(printf '%s\n' "$_versions" | awk -v installed="$_installed" '$1 > installed' | sort -n) $(printf '%s\n' "$_versions" | awk -v installed="$_installed" '$1 <= installed')"
  fi
  for _version in $_order; do
    _tag="v$_version"
    _page="$(curl -fsSL --retry 3 --max-time 45 "$_repo/releases/tag/$_tag")" || continue
    grep -qF "/releases/expanded_assets/$_tag\"" <<<"$_page" || continue
    grep -qiE '>[[:space:]]*pre-?release[[:space:]]*<' <<<"$_page" && continue
    _page="$(curl -fsSL --retry 3 --max-time 45 "$_repo/releases/expanded_assets/$_tag")" || continue
    for _name in $_required; do
      grep -qF "/releases/download/$_tag/$_name\"" <<<"$_page" || continue 2
    done
    download_file "$_repo/releases/download/v$_version/bezhands-release-matrix.json" "$TMP_DIR/matrix.json" || err "download failed: release matrix v$_version" "Не удалось скачать список пакетов выпуска v$_version"
    RELEASES_URL="$_repo/releases/download/v$_version"
    _resolved_full_version="$_version"
    if [ -n "${1:-}" ] && [ "$_newest" -gt "$_version" ]; then
      say "Installing v$_version. Upgrades advance one release at a time. Run this command again afterward; the latest release is v$_newest." "Устанавливается v$_version. Обновления идут по одному выпуску. Затем повторите команду: последний выпуск — v$_newest."
    fi
    return 0
  done
  err "no published full release was found" "Не найден опубликованный выпуск full"
}

# matrix_entry FILE NAME prints "<sha256> <size>" of the one artifact NAME of a
# release matrix, whatever its whitespace layout.
matrix_entry(){
  tr -d '\n\r\t ' < "$1" | grep -o "{[^{}]*\"file\":\"$2\"[^{}]*}" | awk '
    { n++; s = $0
      if (sub(/.*"sha256":"/, "", s)) { sub(/".*/, "", s); sha = s }
      if (match($0, /"size":[0-9]+/)) size = substr($0, RSTART + 7, RLENGTH - 7) }
    END { if (n == 1) print sha, size }'
}

# A managed unified Node host (versioned slots under /opt/gptadmin-node) has no
# split-copy markers: never install a second, split copy here — route to the
# supported guarded upgrade instead.
if [ ! -f "$ENV_FILE" ] && [ -x "${GPTADMIN_NODE_BIN:-/opt/gptadmin-node/current/bin/gptadmin-node}" ]; then
  if [ -e "$CONFIG_DIR" ] || [ -e "$INSTALL_DIR" ] || [ -e "$CLI_PATH" ]; then
    err "This machine has both a split BezHands installation and a managed full installation. They must be upgraded together." "На этой машине есть и раздельная установка BezHands, и управляемая установка full. Их нужно обновлять согласованно."
  fi
  [ "$(id -u)" -eq 0 ] || err "Upgrading a managed full installation requires root." "Для обновления управляемой установки full нужны права root."
  have python3 || err "python3 required" "Для установки нужен python3"
  TMP_DIR="$(mktemp -d)"
  trap 'if [ -z "${_keep_tmp:-}" ]; then rm -rf "$TMP_DIR"; fi' EXIT
  _node_machine="$(uname -m)"
  case "$_node_machine" in
    x86_64) _node_arch=amd64 ;;
    aarch64|arm64) _node_arch=arm64 ;;
    *) _node_arch="$_node_machine" ;;
  esac
  _resolved_full_version=''
  if [ "$RELEASES_URL" = "$_default_releases_url" ]; then
    _node_bin="${GPTADMIN_NODE_BIN:-/opt/gptadmin-node/current/bin/gptadmin-node}"
    _installed_build="$(python3 - "${_node_bin%/bin/*}/manifest.json" <<'PY'
import json, sys
try:
    build = json.load(open(sys.argv[1], encoding='utf-8')).get('build_version')
except (OSError, ValueError, AttributeError):
    build = None
if type(build) is int and build > 0: print(build)
PY
)"
    resolve_default_full_release "$_installed_build"
  else
    download_file "$RELEASES_URL/bezhands-release-matrix.json" "$TMP_DIR/matrix.json" || err "download failed: $RELEASES_URL/bezhands-release-matrix.json" "Не удалось скачать $RELEASES_URL/bezhands-release-matrix.json"
  fi
  _node_pkg_select="$(python3 - "$TMP_DIR/matrix.json" "$_node_arch" "$_resolved_full_version" <<'PY'
import json, pathlib, sys
matrix = json.loads(pathlib.Path(sys.argv[1]).read_bytes())
arch, resolved_version = sys.argv[2:]
if resolved_version and (matrix.get('schema') != 'gptadmin.release-matrix/v2'
                         or type(matrix.get('build_version')) is not int
                         or matrix['build_version'] != int(resolved_version)):
    sys.exit('release matrix does not match the selected Full release version')
artifacts = matrix.get('node_artifacts')
if not isinstance(artifacts, list):
    sys.exit('release matrix has no node_artifacts list')
entries = [item for item in artifacts
           if isinstance(item, dict) and item.get('platform') == 'linux' and item.get('arch') == arch
           and isinstance(item.get('file'), str) and item.get('file')]
if not entries:
    sys.exit(f'release lists no node package for linux/{arch}')
name, digest = entries[0]['file'], entries[0].get('sha256')
if not isinstance(digest, str) or len(digest) != 64:
    sys.exit(f'release matrix sha256 for {name} is missing')
print(name + ' ' + digest.lower())
PY
)" || err "release matrix lists no usable node_artifacts entry (need file + sha256 for linux/$_node_arch)" "В списке пакетов нет подходящей записи node_artifacts: нужны file и sha256 для linux/$_node_arch"
  _node_pkg_name=${_node_pkg_select%% *}
  _matrix_sum=${_node_pkg_select#* }
  PKG=${GPTADMIN_NODE_PACKAGE_URL:-$RELEASES_URL/$_node_pkg_name}
  _node_pkg_file="$TMP_DIR/${PKG##*/}"
  download_file "$PKG" "$_node_pkg_file" || err "download failed: $PKG" "Не удалось скачать $PKG"
  download_file "$PKG.sha256" "$_node_pkg_file.sha256" || err "download failed: $PKG.sha256" "Не удалось скачать $PKG.sha256"
  _expected_sum=""
  read -r _expected_sum _rest < "$_node_pkg_file.sha256" || true
  _actual_sum="$(sha256sum "$_node_pkg_file")"
  _actual_sum=${_actual_sum%% *}
  [ "$_matrix_sum" = "$_expected_sum" ] || err "sha256 mismatch: release matrix sha256 for $_node_pkg_name differs from its sidecar (matrix $_matrix_sum, sidecar $_expected_sum)" "Не совпадает SHA-256 пакета $_node_pkg_name: в списке пакетов $_matrix_sum, в файле SHA-256 $_expected_sum"
  [ "$_matrix_sum" = "$_actual_sum" ] || err "sha256 mismatch for $PKG (matrix $_matrix_sum, got $_actual_sum)" "Не совпадает SHA-256 пакета $PKG: в списке пакетов $_matrix_sum, получено $_actual_sum"
  [ "$_expected_sum" = "$_actual_sum" ] || err "sha256 mismatch for $PKG (expected $_expected_sum, got $_actual_sum)" "Не совпадает SHA-256 пакета $PKG: ожидалось $_expected_sum, получено $_actual_sum"
  tar -tzf "$_node_pkg_file" > "$TMP_DIR/node-members.txt"
  python3 - "$TMP_DIR/node-members.txt" <<'PY'
import sys
for name in open(sys.argv[1], encoding='utf-8', errors='replace').read().splitlines():
    if name.startswith('/') or '..' in name.split('/'):
        sys.exit(f'unsafe member path in Full package: {name}')
PY
  mkdir -p "$TMP_DIR/node"
  tar -xzf "$_node_pkg_file" -C "$TMP_DIR/node" manifest.json scripts/gptadmin_node_manage.py scripts/gptadmin_node_probe.py scripts/gptadmin_node_autoupdate.py scripts/gptadmin_dns_sweb.py cli.py
  COMMIT="$(python3 - "$TMP_DIR/node/manifest.json" "$TMP_DIR/matrix.json" <<'PY'
import json, pathlib, re, sys
def read_commit(path):
    value = json.loads(pathlib.Path(path).read_bytes()).get('git_commit', '')
    if not isinstance(value, str) or not re.fullmatch(r'[0-9a-f]{40}', value):
        sys.exit(f'invalid git_commit in {path}')
    return value
manifest_commit = read_commit(sys.argv[1])
matrix_commit = read_commit(sys.argv[2])
if manifest_commit != matrix_commit:
    sys.exit(f'manifest git_commit {manifest_commit} does not match release matrix git_commit {matrix_commit}')
print(manifest_commit)
PY
)"
  _keep_tmp=1
  exec python3 -u "$TMP_DIR/node/scripts/gptadmin_node_manage.py" site-upgrade --package "$_node_pkg_file" --target-revision "$COMMIT" "$@"
fi

# When installed via: curl -fsSL .../install.sh | sudo bash
# preserve the original invoking user's UID for ShellMCP's default non-root exec mode.
if [ -n "${SUDO_UID:-}" ] && [ "${SUDO_UID:-0}" != "0" ]; then
  export SHELLMCP_DEFAULT_UID="${SHELLMCP_DEFAULT_UID:-$SUDO_UID}"
fi

if [ -n "${SUDO_USER:-}" ] && [ "$SUDO_USER" != "root" ]; then
  export SHELLMCP_DEFAULT_USER="${SHELLMCP_DEFAULT_USER:-$SUDO_USER}"
  if command -v getent >/dev/null 2>&1; then
    _home="$(getent passwd "$SUDO_USER" | cut -d: -f6)"
  else
    _home="$(eval echo ~"$SUDO_USER")"
  fi
  export SHELLMCP_DEFAULT_HOME="${SHELLMCP_DEFAULT_HOME:-$_home}"
fi

mkdir -p "$INSTALL_DIR" "$(dirname "$CLI_PATH")"
TMP_DIR="$(mktemp -d)"
_cli_tmp=""
trap 'rm -rf "$TMP_DIR"; if [ -n "$_cli_tmp" ]; then rm -f "$_cli_tmp"; fi' EXIT

# file_url makes a plain path readable for curl.
file_url(){ case "$1" in /*) printf 'file://%s\n' "$1" ;; *) printf '%s\n' "$1" ;; esac; }

# Linux: the native path. One Go program installs, configures, checks and
# updates; Python is not needed. The role is asked before the first download.
# An explicit CLI_URL (the Python CLI) keeps the Python path.
linux_native_install() {
local _action="${GPTADMIN_INSTALL_ACTION:-}" _role="${GPTADMIN_INSTALL_ROLE:-}" _silent=0 _interactive=0 _native_cli=0 _choice
if [ "${GPTADMIN_INSTALL_SILENT:-0}" = "1" ] || [ "${GPTADMIN_INSTALL_SILENT:-}" = "true" ]; then _silent=1; fi
if [ "$EXISTING_INSTALL" = "1" ] && [ -z "$_action" ]; then
  _action="update"
  if tty_usable && [ "$_silent" = 0 ]; then
    echo
    say "Existing BezHands installation found: $ENV_FILE" "Найдена существующая установка BezHands: $ENV_FILE"
    say "  1) Update the existing installation (default)" "  1) Обновить существующую установку (по умолчанию)"
    say "  2) Run setup again from the beginning" "  2) Запустить настройку заново"
    message "Your choice [1]: " "Ваш выбор [1]: " > /dev/tty
    read -r _choice < /dev/tty || _choice=""
    case "${_choice:-1}" in
      2|setup|Setup|SETUP) _action="setup" ;;
      *) _action="update" ;;
    esac
  fi
fi
[ -n "$_action" ] || _action="setup"
if [ -z "$_role" ] && [ "$EXISTING_INSTALL" = "1" ] && [ -f "$ENV_FILE" ]; then
  _role="$(sed -n 's/^GPTADMIN_INSTALL_ROLE=//p' "$ENV_FILE" | head -n 1)"
  case "$_role" in full|Full|FULL) _role=node ;; client|Client|CLIENT) _role=executor ;; esac
  if [ -z "$_role" ]; then
    # A 1279/1280 installation without a role: Full covers both of its layouts.
    _role=node
    if [ "$(sed -n 's/^INSTALL_HUB=//p' "$ENV_FILE" | head -n 1)" != "true" ] && [ "$(sed -n 's/^INSTALL_SHELLMCP=//p' "$ENV_FILE" | head -n 1)" = "true" ]; then
      _role=executor
    fi
  fi
fi
if [ -z "$_role" ]; then
  if [ "$_silent" = 1 ]; then
    problem "For unattended installation, set GPTADMIN_INSTALL_ROLE=full or GPTADMIN_INSTALL_ROLE=client." "Для установки без вопросов задайте GPTADMIN_INSTALL_ROLE=full или GPTADMIN_INSTALL_ROLE=client."
    exit 2
  fi
  if ! tty_usable; then
    problem "No terminal is available. Set GPTADMIN_INSTALL_ROLE=full (hub and client) or GPTADMIN_INSTALL_ROLE=client (connect to an existing hub)." "Терминала нет. Задайте GPTADMIN_INSTALL_ROLE=full (хаб и клиент) или GPTADMIN_INSTALL_ROLE=client (подключение к существующему хабу)." 
    exit 2
  fi
  echo
  say "What would you like to install?" "Что установить?"
  say "  1) full   — hub and client on this machine" "  1) full   — хаб и клиент на этой машине"
  say "  2) client — connects to an existing hub" "  2) клиент — подключается к существующему хабу"
  message "Your choice (1 or 2, Enter to cancel): " "Ваш выбор (1 или 2, Enter — отмена): " > /dev/tty
  read -r _choice < /dev/tty || _choice=""
  case "$_choice" in
    1|full|Full|FULL) _role=node ;;
    2|client|Client|CLIENT) _role=executor ;;
    *) say "No changes were made." "Ничего не изменено."; exit 2 ;;
  esac
  export GPTADMIN_INSTALL_ROLE="$_role"
fi
if [ -x "$CLI_PATH" ] && [ "$(head -c 4 "$CLI_PATH" 2>/dev/null)" = "$(printf '\177ELF')" ]; then
  _native_cli=1
fi
if [ "$_native_cli" = 0 ]; then
  # Bootstrap: the role bundle carries the program; its digest is published next to it.
  if [ "$_role" = executor ]; then _pkg="${PKG_SHELLMCP_URL:-}"; else _pkg="${PKG_HUB_URL:-${PKG_ALL_URL:-}}"; fi
  if [ -z "$_pkg" ]; then
    if [ "$RELEASES_URL" = "$_default_releases_url" ]; then resolve_default_full_release; fi
    if [ "$_role" = executor ]; then _pkg="$RELEASES_URL/bezhands-$GPTADMIN_PLATFORM-$GPTADMIN_ARCH-client.tar.gz"; else _pkg="$RELEASES_URL/bezhands-$GPTADMIN_PLATFORM-$GPTADMIN_ARCH-full.tar.gz"; fi
  fi
  _pkg_name=${_pkg##*/}
  if [ "${_pkg%/*}" != "$RELEASES_URL" ] || [ ! -f "$TMP_DIR/matrix.json" ]; then
    download_file "$(file_url "${_pkg%/*}/bezhands-release-matrix.json")" "$TMP_DIR/matrix.json" || err "download failed: release matrix next to $_pkg_name" "Не удалось скачать список пакетов рядом с $_pkg_name"
  fi
  _entry="$(matrix_entry "$TMP_DIR/matrix.json" "$_pkg_name")" || _entry=""
  _expected_sum=${_entry%% *}
  _expected_size=${_entry#* }
  [ "${#_expected_sum}" = 64 ] && [ -n "$_expected_size" ] || err "release matrix has no verified entry for $_pkg_name" "В списке пакетов нет проверенной записи для $_pkg_name"
  download_file "$(file_url "$_pkg")" "$TMP_DIR/$_pkg_name" || err "download failed: $_pkg" "Не удалось скачать $_pkg"
  _actual_sum="$(sha256sum "$TMP_DIR/$_pkg_name")"
  _actual_sum=${_actual_sum%% *}
  [ "$_expected_sum" = "$_actual_sum" ] || err "sha256 mismatch for $_pkg (expected $_expected_sum, got $_actual_sum)" "Не совпадает SHA-256 пакета $_pkg: ожидалось $_expected_sum, получено $_actual_sum"
  [ "$_expected_size" = "$(wc -c <"$TMP_DIR/$_pkg_name")" ] || err "size mismatch for $_pkg (expected $_expected_size)" "Не совпадает размер пакета $_pkg: ожидалось $_expected_size байт"
  mv "$TMP_DIR/matrix.json" "$TMP_DIR/bezhands-release-matrix.json"
  tar -xzOf "$TMP_DIR/$_pkg_name" ./bin/bezhands > "$TMP_DIR/bezhands" 2>/dev/null || tar -xzOf "$TMP_DIR/$_pkg_name" bin/bezhands > "$TMP_DIR/bezhands" 2>/dev/null \
    || err "$_pkg_name carries no native bezhands: this release predates the native installer, install the current release" "В $_pkg_name нет нативной программы bezhands: этот выпуск вышел до появления нативного установщика. Установите текущий выпуск."
  [ "$(head -c 4 "$TMP_DIR/bezhands")" = "$(printf '\177ELF')" ] || err "$_pkg_name has no native bezhands for $GPTADMIN_PLATFORM/$GPTADMIN_ARCH" "В $_pkg_name нет нативной программы bezhands для $GPTADMIN_PLATFORM/$GPTADMIN_ARCH"
  # Rename over an existing symlink, never overwrite its version-slot target.
  _cli_tmp="$(mktemp "${CLI_PATH}.new.XXXXXX")"
  cat "$TMP_DIR/bezhands" > "$_cli_tmp" && chmod 0755 "$_cli_tmp"
  mv -f "$_cli_tmp" "$CLI_PATH"
  _cli_tmp=""
fi
export GPTADMIN_HOME="$INSTALL_DIR"
_pkg_flag=--pkg-all
_explicit_pkg="${PKG_HUB_URL:-${PKG_ALL_URL:-$RELEASES_URL/bezhands-$GPTADMIN_PLATFORM-$GPTADMIN_ARCH-full.tar.gz}}"
if [ "$_role" = executor ]; then
  _pkg_flag=--pkg-shellmcp
  _explicit_pkg="${PKG_SHELLMCP_URL:-$RELEASES_URL/bezhands-$GPTADMIN_PLATFORM-$GPTADMIN_ARCH-client.tar.gz}"
fi
case "$_action" in
  update|reinstall)
    # The saved role decides; it is never asked again.
    _args=(--$INSTALL_MODE update)
    if [ "$_action" = "reinstall" ]; then _args+=(--force); fi
    ;;
  setup)
    _args=(--$INSTALL_MODE setup --role "$_role")
    if [ "$_silent" = 1 ] || ! tty_usable; then
      if [ "$_silent" = 0 ]; then say "No terminal is available. Installing without prompts, as with GPTADMIN_INSTALL_SILENT=1." "Терминала нет — установка без вопросов, как с GPTADMIN_INSTALL_SILENT=1."; fi
      _args+=(--silent)
    else
      _interactive=1
    fi
    ;;
  *) err "unknown GPTADMIN_INSTALL_ACTION=$_action (use update or setup)" "Неизвестное значение GPTADMIN_INSTALL_ACTION=$_action: укажите update или setup" ;;
esac
if [ "$_native_cli" = 1 ]; then
  # A mirror or an explicit package is handed on as is; the native CLI verifies the digest itself.
  if [ "$RELEASES_URL" != "$_default_releases_url" ] || [ -n "${PKG_SHELLMCP_URL:-}" ] || [ -n "${PKG_HUB_URL:-}" ] || [ -n "${PKG_ALL_URL:-}" ]; then
    _args+=("$_pkg_flag" "$_explicit_pkg")
  fi
else
  _args+=("$_pkg_flag" "$TMP_DIR/$_pkg_name")
fi
set +e
if [ "$_interactive" = 1 ]; then "$CLI_PATH" "${_args[@]}" < /dev/tty; else "$CLI_PATH" "${_args[@]}"; fi
exit $?
}

if [ "$_os" = linux ] && [ -z "$_custom_cli" ]; then
  linux_native_install
  exit $?
fi

have python3 || err "python3 required" "Для установки нужен python3"

resolve_packages() {
if [ "$RELEASES_URL" = "$_default_releases_url" ] && { [ -z "${PKG_ALL_URL:-}" ] || [ -z "${PKG_SHELLMCP_URL:-}" ]; }; then
  resolve_default_full_release
  if [ -z "${PKG_ALL_URL:-}" ]; then
    [ -n "$_custom_cli" ] || CLI_URL=''
    export PKG_BASE_URL="$RELEASES_URL"
  fi
  python3 - "$TMP_DIR/matrix.json" "$_resolved_full_version" "${PKG_ALL_URL:+custom}" "${PKG_SHELLMCP_URL:+custom}" "bezhands-${GPTADMIN_PLATFORM}-${GPTADMIN_ARCH}" <<'PY'
import json, pathlib, sys
data = pathlib.Path(sys.argv[1]).read_bytes()
if len(data) > 4 * 1024 * 1024: sys.exit('Release matrix exceeds installer limit')
matrix = json.loads(data)
assets = {item['file'] for item in matrix['artifacts']}
required = {sys.argv[5] + '-' + edition + '.tar.gz' for edition, custom in (('full', sys.argv[3]), ('client', sys.argv[4])) if not custom}
if matrix.get('schema') != 'gptadmin.release-matrix/v2' or matrix.get('build_version') != int(sys.argv[2]) or not required <= assets:
    sys.exit('Release matrix does not contain the requested packages')
PY
fi
PKG_ALL_URL=${PKG_ALL_URL:-$RELEASES_URL/bezhands-${GPTADMIN_PLATFORM}-${GPTADMIN_ARCH}-full.tar.gz}
PKG_HUB_URL=${PKG_HUB_URL:-$PKG_ALL_URL}
PKG_SHELLMCP_URL=${PKG_SHELLMCP_URL:-$RELEASES_URL/bezhands-${GPTADMIN_PLATFORM}-${GPTADMIN_ARCH}-client.tar.gz}
}

if ! { { [ "${GPTADMIN_INSTALL_ROLE:-}" = executor ] && [ -n "${PKG_SHELLMCP_URL:-}" ]; } || { [ "${GPTADMIN_INSTALL_ROLE:-}" = node ] && [ -n "${PKG_HUB_URL:-}" ]; }; } || { [ -n "${PKG_ALL_URL:-}" ] && ! { [ "${GPTADMIN_INSTALL_ROLE:-}" = node ] && [ -n "${PKG_HUB_URL:-}" ]; }; } || [ "$RELEASES_URL" != "$_default_releases_url" ]; then
  resolve_packages
fi

# 1) CLI
if [ -n "$CLI_URL" ] && download_file "$CLI_URL" "$TMP_DIR/gptadmin.py"; then
  say "[1/2] Downloaded Python CLI" "[1/2] Интерфейс командной строки на Python скачан"
else
  say "[1/2] Loading CLI from verified package" "[1/2] Загружается интерфейс командной строки из проверенного пакета"
  [ -n "${PKG_ALL_URL:-}" ] || resolve_packages
  download_file "$PKG_ALL_URL" "$TMP_DIR/pkg.tar.gz"
  _bootstrap_matrix="${PKG_ALL_URL%/*}/bezhands-release-matrix.json"
  if [ -n "${_resolved_full_version:-}" ] && [ "${PKG_ALL_URL%/*}" = "$RELEASES_URL" ]; then
    cp "$TMP_DIR/matrix.json" "$TMP_DIR/bootstrap-matrix.json"
  elif [ -n "${GPTADMIN_RELEASE_MATRIX_URL:-}" ]; then
    download_file "$GPTADMIN_RELEASE_MATRIX_URL" "$TMP_DIR/bootstrap-matrix.json"
    _matrix_status=0
    python3 - "$TMP_DIR/bootstrap-matrix.json" "$PKG_ALL_URL" <<'PY' || _matrix_status=$?
import json, pathlib, sys, urllib.parse
matrix = json.loads(pathlib.Path(sys.argv[1]).read_bytes())
if matrix.get('schema') != 'gptadmin.release-matrix/v2' or not isinstance(matrix.get('artifacts'), list) or not all(isinstance(x, dict) for x in matrix['artifacts']): sys.exit(2)
name = pathlib.PurePosixPath(urllib.parse.urlsplit(sys.argv[2]).path).name
sys.exit(0 if any(x.get('file') == name for x in matrix.get('artifacts', [])) else 1)
PY
    [ "$_matrix_status" -ne 2 ] || err "Invalid bootstrap release digest manifest" "Некорректный список контрольных сумм выпуска"
    if [ "$_matrix_status" -ne 0 ]; then
      download_file "$_bootstrap_matrix" "$TMP_DIR/bootstrap-matrix.json"
    fi
  else
    download_file "$_bootstrap_matrix" "$TMP_DIR/bootstrap-matrix.json"
  fi
  python3 - "$TMP_DIR/bootstrap-matrix.json" "$PKG_ALL_URL" "$TMP_DIR/pkg.tar.gz" <<'PY'
import hashlib, json, pathlib, re, sys, urllib.parse
matrix = json.loads(pathlib.Path(sys.argv[1]).read_bytes())
name = pathlib.PurePosixPath(urllib.parse.urlsplit(sys.argv[2]).path).name
items = [x for x in matrix.get('artifacts', []) if x.get('file') == name]
if matrix.get('schema') != 'gptadmin.release-matrix/v2' or len(items) != 1:
    sys.exit('Invalid bootstrap release digest manifest')
item, path = items[0], pathlib.Path(sys.argv[3])
digest = item.get('sha256', '')
if not isinstance(digest, str) or not re.fullmatch('[0-9a-f]{64}', digest) or type(item.get('size')) is not int or item['size'] != path.stat().st_size:
    sys.exit('Invalid bootstrap archive digest or size')
with path.open('rb') as source:
    actual = hashlib.file_digest(source, 'sha256').hexdigest() if hasattr(hashlib, 'file_digest') else None
    if actual is None:
        h = hashlib.sha256()
        for block in iter(lambda: source.read(1024 * 1024), b''): h.update(block)
        actual = h.hexdigest()
if actual != digest: sys.exit('Bootstrap archive digest mismatch')
PY
  python3 - "$TMP_DIR/pkg.tar.gz" "$TMP_DIR/gptadmin.py" <<'PY'
import pathlib, sys, tarfile
with tarfile.open(sys.argv[1], 'r:gz') as archive:
    for member in archive:
        if member.name in ('./cli/gptadmin.py', 'cli/gptadmin.py') and member.isfile():
            pathlib.Path(sys.argv[2]).write_bytes(archive.extractfile(member).read())
            break
    else: sys.exit('cli/gptadmin.py not found in package')
PY
  if [ -z "$CLI_URL" ]; then
    _verified_package_url="$PKG_ALL_URL"
    _cached="$TMP_DIR/${PKG_ALL_URL##*/}"
    mv "$TMP_DIR/pkg.tar.gz" "$_cached"
    mv "$TMP_DIR/matrix.json" "$TMP_DIR/bezhands-release-matrix.json"
    if [ "$PKG_HUB_URL" = "$PKG_ALL_URL" ]; then PKG_HUB_URL="$_cached"; fi
    export PKG_ALL_URL="$_cached"
  fi
fi
[ -n "${PKG_ALL_URL:-}" ] || PKG_ALL_URL="$RELEASES_URL/bezhands-${GPTADMIN_PLATFORM}-${GPTADMIN_ARCH}-full.tar.gz"
PKG_HUB_URL=${PKG_HUB_URL:-$PKG_ALL_URL}
PKG_SHELLMCP_URL=${PKG_SHELLMCP_URL:-$RELEASES_URL/bezhands-${GPTADMIN_PLATFORM}-${GPTADMIN_ARCH}-client.tar.gz}
# Rename over an existing symlink, never overwrite its version-slot target.
_cli_tmp="$(mktemp "${CLI_PATH}.new.XXXXXX")"
install -m 0755 "$TMP_DIR/gptadmin.py" "$_cli_tmp"
python3 -c 'import os, sys; os.replace(sys.argv[1], sys.argv[2])' "$_cli_tmp" "$CLI_PATH"
_cli_tmp=""
export GPTADMIN_HOME="$INSTALL_DIR"

# 2) Existing install -> update by default. Fresh install -> interactive setup.
ACTION="${GPTADMIN_INSTALL_ACTION:-}"
if [ -z "$ACTION" ] && [ "$EXISTING_INSTALL" = "1" ]; then
  ACTION="update"
  if tty_usable && [ -z "${GPTADMIN_INSTALL_SILENT:-}" ] && { [ "${GPTADMIN_INSTALL_ROLE:-}" != executor ] || [ -z "${GPTADMIN_SETUP_HUB_URL:-}" ]; }; then
    echo
    say "Existing BezHands installation found: $ENV_FILE" "Найдена существующая установка BezHands: $ENV_FILE"
    say "  1) Update the existing installation (default)" "  1) Обновить существующую установку (по умолчанию)"
    say "  2) Run setup again from the beginning" "  2) Запустить настройку заново"
    message "Your choice [1]: " "Ваш выбор [1]: " > /dev/tty
    read -r _choice < /dev/tty || _choice=""
    case "${_choice:-1}" in
      2|setup|Setup|SETUP) ACTION="setup" ;;
      *) ACTION="update" ;;
    esac
  fi
fi
if [ -z "$ACTION" ]; then
  ACTION="setup"
fi

if [ "$ACTION" = "update" ] || [ "$ACTION" = "reinstall" ]; then
  _update_args=(update --$INSTALL_MODE --pkg-all "$PKG_ALL_URL" --pkg-hub "$PKG_HUB_URL" --pkg-shellmcp "$PKG_SHELLMCP_URL")
  if [ "$ACTION" = "reinstall" ]; then _update_args+=(--force); fi
  "$CLI_PATH" "${_update_args[@]}" || err "$ACTION failed" "Не удалось выполнить $ACTION"
elif [ "$ACTION" = "setup" ]; then
  if ! tty_usable && [ -z "${GPTADMIN_INSTALL_SILENT:-}" ]; then
    say "No terminal is available. Installing without prompts, as with GPTADMIN_INSTALL_SILENT=1." "Терминала нет — установка без вопросов, как с GPTADMIN_INSTALL_SILENT=1."
  fi
  if [ "${GPTADMIN_INSTALL_SILENT:-0}" = "1" ] || [ "${GPTADMIN_INSTALL_SILENT:-}" = "true" ] || { [ "${GPTADMIN_INSTALL_ROLE:-}" = executor ] && [ -n "${GPTADMIN_SETUP_HUB_URL:-}" ]; } || ! tty_usable; then
    _setup_tunnel="${GPTADMIN_SETUP_TUNNEL:-frp}"
    _setup_args=(setup --$INSTALL_MODE --silent --tunnel "$_setup_tunnel" --pkg-all "$PKG_ALL_URL" --pkg-hub "$PKG_HUB_URL" --pkg-shellmcp "$PKG_SHELLMCP_URL")
    if [ -n "${GPTADMIN_INSTALL_ROLE:-}" ]; then
      _setup_args+=(--role "$GPTADMIN_INSTALL_ROLE")
    fi
    if [ -n "${GPTADMIN_SETUP_HUB_URL:-}" ]; then
      _setup_args+=(--hub-url "$GPTADMIN_SETUP_HUB_URL")
    fi
    case "${GPTADMIN_SETUP_GREPMESH:-1}" in
      0|false|FALSE|no|NO|off|OFF) _setup_args+=(--no-grepmesh) ;;
    esac
    "$CLI_PATH" "${_setup_args[@]}" || err "setup failed" "Не удалось выполнить настройку"
  elif [ -t 0 ]; then
    "$CLI_PATH" setup --$INSTALL_MODE --pkg-all "$PKG_ALL_URL" --pkg-hub "$PKG_HUB_URL" --pkg-shellmcp "$PKG_SHELLMCP_URL" || err "setup failed" "Не удалось выполнить настройку"
  else
    "$CLI_PATH" setup --$INSTALL_MODE --pkg-all "$PKG_ALL_URL" --pkg-hub "$PKG_HUB_URL" --pkg-shellmcp "$PKG_SHELLMCP_URL" < /dev/tty || err "setup failed" "Не удалось выполнить настройку"
  fi
else
  err "unknown GPTADMIN_INSTALL_ACTION=$ACTION (use update or setup)" "Неизвестное значение GPTADMIN_INSTALL_ACTION=$ACTION: укажите update или setup"
fi

printf '\n'
say "BezHands CLI installed: $CLI_PATH" "Интерфейс командной строки BezHands установлен: $CLI_PATH"
say "Installation mode: $INSTALL_MODE" "Режим установки: $INSTALL_MODE"
say "Role setup: bezhands setup --help" "Настройка ролей: bezhands setup --help"
say "Package: ${_verified_package_url:-$PKG_ALL_URL}" "Пакет: ${_verified_package_url:-$PKG_ALL_URL}"
say "Example commands:" "Примеры команд:"
say "  bezhands update           # update the installation" "  bezhands update           # обновить установку"
echo "  bezhands status"
say "  bezhands tokens           # check AdminPassword/OAuth status without showing secrets" "  bezhands tokens           # проверить состояние AdminPassword/OAuth, не показывая секреты"
say "  bezhands server status    # check the hub" "  bezhands server status    # проверить хаб"
say "  bezhands client status    # check the client" "  bezhands client status    # проверить клиент"
say "  bezhands port 4555        # change the hub port" "  bezhands port 4555        # сменить порт хаба"
say "  bezhands uninstall        # uninstall BezHands" "  bezhands uninstall        # удалить BezHands"
printf '\n'
