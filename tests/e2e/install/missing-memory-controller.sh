#!/usr/bin/env bash
# Run in a disposable mount/PID/network namespace; the simulated cgroup is
# mounted only there. No host paths or services are changed.
set -euo pipefail
repo=$(cd "$(dirname "$0")/../../.." && pwd)
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
ns=(unshare --mount --pid --fork --mount-proc --net)
if (( EUID != 0 )); then ns+=(--user --map-root-user); fi
"${ns[@]}" bash -ceu '
  mount --make-rprivate /
  mkdir "$2/units"
  mount --bind "$2/units" /etc/systemd/system
  mount --bind "$1/tests/fixtures/cgroup2-no-memory" /sys/fs/cgroup
  mount -o remount,bind,ro /sys/fs/cgroup
  export GPTADMIN_HOME="$2/product" GPTADMIN_CONFIG_DIR="$2/config" GPTADMIN_CLI_PATH="$2/bin/bezhands"
  export GPTADMIN_INSTALL_MODE=system
  unset SUDO_USER SUDO_UID
  export GPTADMIN_NODE_BIN="$2/no-managed-node"
  export CLI_URL="file://$1/cli.py" PKG_ALL_URL="file://$2/never-open.tar.gz"
  export PKG_HUB_URL="$PKG_ALL_URL" PKG_SHELLMCP_URL="$PKG_ALL_URL"
  export GPTADMIN_INSTALL_ACTION=setup GPTADMIN_INSTALL_SILENT=1 GPTADMIN_INSTALL_ROLE=full
  export GPTADMIN_SETUP_TUNNEL=none GPTADMIN_SETUP_GREPMESH=0
  # The archive must never be reached. A file URL keeps RED hermetic.
  if bash "$1/deploy/install.sh" >"$2/bootstrap" 2>&1; then
    cat "$2/bootstrap"
    exit 1
  fi
  cat "$2/bootstrap"
  grep -F "memory controller unavailable" "$2/bootstrap"
  test ! -e "$GPTADMIN_HOME"
  test ! -e "$GPTADMIN_CONFIG_DIR"
  test ! -e "$GPTADMIN_CLI_PATH"
  if python3 "$1/cli.py" setup --system --silent --role full --tunnel none \
      --no-grepmesh --pkg-hub "file://$2/never-open.tar.gz" >"$2/output" 2>&1; then
    cat "$2/output"
    exit 1
  fi
  cat "$2/output"
  grep -F "memory controller unavailable" "$2/output"
  test ! -e "$GPTADMIN_HOME/bin"
  test ! -e "$GPTADMIN_CONFIG_DIR/gptadmin.env"
  test ! -e "$GPTADMIN_CLI_PATH"
  test -z "$(ls -A "$2/units")"
  echo "cgroup preflight rejected Full before archive or service setup ($(uname -m))"
  if [[ -n "$3" ]]; then
    # Deliberately request a hard limit. Exercise the exact packaged binary
    # with the same /proc/self/cgroup membership as the failed service.
    printf "0::/system.slice/gptadmin-hub.service\n" >"$2/process-cgroup"
    status=0
    (
      mount --bind "$2/process-cgroup" /proc/$BASHPID/cgroup
      export GPTADMIN_NODE_BUDGET=1 GPTADMIN_HUB_MEMORY_MIB=192
      exec "$3"
    ) >"$2/node" 2>&1 || status=$?
    cat "$2/node"
    test "$status" = 78
    grep -F "memory controller unavailable at /sys/fs/cgroup/cgroup.controllers" "$2/node"
    echo "Node rejected the explicit hard budget without starting (exit $status)"
  fi
' _ "$repo" "$scratch" "${1:-}"
