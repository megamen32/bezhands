#!/bin/bash
# BezHands system Client for macOS: a LaunchDaemon from a pinned release archive.
#
#   sudo bash install-client.sh --hub https://hub.example [--name NAME]
#
# The archive is checked against the pinned SHA-256 before anything is
# installed. The Client enrolls itself; the Server owner approves the device
# by the fingerprint printed at the end. Ordinary commands run as the user who
# called sudo; root commands go through GPTAdmin Approval (install.sh --system).

CLIENT_RELEASE=v1278
CLIENT_SHA256_arm64=d2bba709ede994400840ff3b0d889de3a7da985e9197e4daaa68b36aac2c01db
CLIENT_SHA256_x64=b324267e0687095469cffaebbb14f04e24e18dbcf3f8cf5af911fc71a4cec390
CLIENT_URL=https://github.com/megamen32/bezhands/releases/download

LABEL=com.bezhands.client
BASE=/Library/PrivilegedHelperTools/$LABEL
PLIST=/Library/LaunchDaemons/$LABEL.plist

die() { echo "BezHands Client: $*" >&2; exit 1; }

verify_sha256() { # file expected
  local actual
  actual=$(shasum -a 256 "$1" | cut -d' ' -f1) || return 1
  [[ $actual == "$2" ]]
}

# sed, not ${v//x/y}: in bash 5.2 an "&" in that replacement means the match,
# in the bash 3.2 of macOS it does not. "\&" is a literal "&" in BSD and GNU sed.
xml_escape() { printf '%s' "$1" | sed -e 's/&/\&amp;/g' -e 's/</\&lt;/g' -e 's/>/\&gt;/g'; }

# Adapters, replaced in tests.
preflight() {
  [[ $(uname -s) == Darwin ]] || die 'macOS only'
  [[ $EUID == 0 && ${SUDO_USER:-root} != root ]] || die 'run in Terminal: sudo bash install-client.sh --hub URL'
  user=$(id -un "$SUDO_USER")
  home=$(dscl . -read "/Users/$user" NFSHomeDirectory | cut -d' ' -f2-)
  [[ $home == /* && -d $home ]] || die "no home directory for $user"
  case $(uname -m) in
    arm64) client_arch=arm64 ;;
    x86_64) client_arch=x64 ;;
    *) die "unsupported Mac: $(uname -m)" ;;
  esac
}
fetch() { curl -qfsSL --proto '=https' --retry 2 "$1" -o "$2"; }
random_token() { od -An -tx1 -N32 /dev/urandom | tr -d ' \n'; }

plist_xml() { # hub name token user home
  local key value
  printf '%s\n' '<?xml version="1.0" encoding="UTF-8"?>' \
    '<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">' \
    '<plist version="1.0"><dict>' \
    "<key>Label</key><string>$LABEL</string>" \
    "<key>ProgramArguments</key><array><string>$BASE/shellmcp</string></array>" \
    '<key>KeepAlive</key><true/><key>RunAtLoad</key><true/>' \
    '<key>EnvironmentVariables</key><dict>'
  while read -r key value; do
    printf '<key>%s</key><string>%s</string>\n' "$key" "$(xml_escape "$value")"
  done <<EOF
HUB_URL $1
SHELL_NAME $2
SHELL_TOKEN $3
SHELL_HOST 127.0.0.1
SHELL_IDENTITY_DIR $BASE
SHELL_SPOOL_DIR $BASE/spool
SHELL_DEFAULT_USER $4
SHELL_DEFAULT_HOME $5
SHELL_DEFAULT_CWD $5
EOF
  printf '%s\n' '</dict></dict></plist>'
}

main() (
  set -euo pipefail
  umask 077
  local hub='' name=''
  while (($#)); do
    case $1 in
      --hub) hub=${2:-}; shift 2 ;;
      --name) name=${2:-}; shift 2 ;;
      *) die "unknown argument: $1" ;;
    esac
  done
  [[ $hub =~ ^https://[A-Za-z0-9.-]+(:[0-9]+)?(/[A-Za-z0-9._~/-]*)?$ ]] || die 'expected --hub https://HOST'
  preflight
  name=${name:-mac-$(printf '%s' "$user" | tr -c 'a-z0-9' '-' | cut -c1-24)}
  [[ $name =~ ^[a-z0-9][a-z0-9-]{0,62}$ ]] || die 'name: lowercase letters, digits and dashes'
  if [[ -e $PLIST ]]; then
    [[ -s $BASE/shellmcp_identity.json ]] || die "$PLIST exists without an identity; remove it first"
    launchctl print "system/$LABEL" >/dev/null 2>&1 || launchctl bootstrap system "$PLIST"
    plutil -extract fingerprint raw -o - "$BASE/shellmcp_identity.json"
    exit 0
  fi
  local sha_var=CLIENT_SHA256_$client_arch tmp
  tmp=$(mktemp -d "${TMPDIR:-/private/tmp}/bez-client.XXXXXXXX")
  trap 'rm -rf "$tmp"' EXIT
  echo "Загрузка BezHands Client $CLIENT_RELEASE ($client_arch)…"
  fetch "$CLIENT_URL/$CLIENT_RELEASE/bezhands-macos-$client_arch-client.tar.gz" "$tmp/client.tgz"
  verify_sha256 "$tmp/client.tgz" "${!sha_var}" || die "SHA-256 of the archive does not match $CLIENT_RELEASE; nothing installed"
  tar -xzf "$tmp/client.tgz" -C "$tmp" ./bin/shellmcp
  plist_xml "$hub" "$name" "$(random_token)" "$user" "$home" >"$tmp/client.plist"
  plutil -lint "$tmp/client.plist" >/dev/null
  mkdir -p /Library/PrivilegedHelperTools
  mkdir -m 700 "$BASE"
  install -o root -g wheel -m 700 "$tmp/bin/shellmcp" "$BASE/shellmcp"
  install -o root -g wheel -m 600 "$tmp/client.plist" "$PLIST"
  launchctl bootstrap system "$PLIST"
  for _ in {1..20}; do
    sleep 1
    [[ -s $BASE/shellmcp_identity.json ]] || continue
    echo "BezHands Client $name запущен. Подтвердите устройство на сервере $hub по отпечатку:"
    plutil -extract fingerprint raw -o - "$BASE/shellmcp_identity.json"
    exit 0
  done
  die 'the Client did not start; see: sudo launchctl print system/'"$LABEL"
)

[[ ${BEZHANDS_INSTALLER_SOURCE_ONLY:-} == 1 ]] || main "$@"
