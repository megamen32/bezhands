#!/usr/bin/env bash
# Real systemd migration test. The caller supplies a disposable PID-1 systemd
# container with a package already installed by the ordinary native installer.
set -euo pipefail
[[ "${GPTADMIN_SYSTEMD_MIGRATION_FIXTURE:-}" == 1 && -f /.dockerenv ]]
[[ "$(cat /proc/1/comm)" == systemd ]]
good="${1:?expected the known-good local fixture package}"
[[ "$good" == /work/* && -f "$good" ]]
[[ -z "${GPTADMIN_RELEASE_MATRIX_URL:-}" ]]
units=/etc/systemd/system
old=gptadmin-hub.service
current=bezhands-full.service
node=/opt/gptadmin/bin/gptadmin-node
cli=/usr/local/bin/bezhands
# Refuse to test the legacy Python bootstrap by accident.
test "$(head -c 4 "$cli")" = "$(printf '\177ELF')"

assert_inactive() {
  if systemctl is-active --quiet "$1"; then
    echo "fixture unit must not be active: $1" >&2
    exit 1
  fi
}

wait_healthy() {
  local unit="$1" pid
  for _ in $(seq 1 30); do
    if systemctl is-active --quiet "$unit" &&
       curl --fail --silent --max-time 2 http://127.0.0.1:9001/healthz >/dev/null &&
       curl --fail --silent --max-time 2 http://127.0.0.1:9001/version |
         python3 -c 'import json,sys; p=json.load(sys.stdin); sys.exit(not (p.get("ok") and p.get("name") in ("gptadmin_hub","gptadmin-go-hub")))' 2>/dev/null; then
      pid="$(systemctl show -p MainPID --value "$unit")"
      test "$pid" -gt 1
      test "$(readlink "/proc/$pid/exe")" = "$node"
      return
    fi
    sleep 1
  done
  echo "fixture did not become healthy: $unit" >&2
  return 1
}

wait_healthy "$current"
test "$(readlink "$units/$old")" = "$current"
# Seed the old naming state using the working binary from THIS fixture, not a
# historical release. The product installer below must migrate that state.
# Automatic updates are disabled in this fixture throughout.
assert_inactive bezhands-update.timer
systemctl stop "$current"
systemctl disable "$current"
mv -f "$units/$current" "$units/$old"
systemctl daemon-reload
systemctl enable --now "$old"
wait_healthy "$old"
test -f "$units/$old"
test ! -L "$units/$old"
test ! -e "$units/$current"
test ! -L "$units/$current"
assert_inactive "$current"
old_unit_sha="$(sha256sum "$units/$old" | cut -d' ' -f1)"
old_node_sha="$(sha256sum "$node" | cut -d' ' -f1)"
old_build_sha="$(sha256sum /opt/gptadmin/gptadmin_installed_build.json | cut -d' ' -f1)"

# A deliberately unhealthy but normally digest/size-verified local candidate.
# Only a fixture archive/matrix in /tmp is created; the genuine release
# package and its matrix stay read-only. /bin/false is executable native ELF
# on this Ubuntu container and cannot serve a healthy request.
bad_dir="$(mktemp -d)"
trap 'rm -rf "$bad_dir"' EXIT
bad="$bad_dir/bezhands-ubuntu-x64-full.tar.gz"
python3 - "$good" "$bad" "$cli" <<'PY_BAD'
import hashlib
import io
import json
import pathlib
import sys
import tarfile

good, bad, cli = map(pathlib.Path, sys.argv[1:])
matrix_path = good.parent / "bezhands-release-matrix.json"
version = json.loads(matrix_path.read_text())["build_version"]
with tarfile.open(bad, "w:gz") as archive:
    for source, name in [(cli, "bin/bezhands"),
                         (pathlib.Path("/bin/false"), "bin/gptadmin-node")]:
        data = source.read_bytes()
        assert data.startswith(b"\x7fELF"), name
        member = tarfile.TarInfo(name)
        member.mode = 0o755
        member.size = len(data)
        archive.addfile(member, io.BytesIO(data))
digest = hashlib.sha256(bad.read_bytes()).hexdigest()
fixture_matrix = {
    "schema": "gptadmin.release-matrix/v2",
    "build_version": version,
    # Synthetic identifier, never a published release or source receipt.
    "git_commit": digest[:40],
    "artifacts": [{
        "platform": "ubuntu", "arch": "x64", "edition": "full",
        "file": bad.name, "sha256": digest, "size": bad.stat().st_size,
    }],
}
(bad.parent / "bezhands-release-matrix.json").write_text(json.dumps(fixture_matrix))
PY_BAD

# A refusal before activation is not rollback evidence. Require the candidate
# to reach the health check, fail it, and report completed automatic rollback.
if env GPTADMIN_AUTO_UPDATE=0 GPTADMIN_HEALTH_TIMEOUT_S=5 \
    "$cli" --system update --force --pkg-hub "$bad" >"$bad_dir/update.log" 2>&1; then
  echo "unhealthy fixture candidate unexpectedly succeeded" >&2
  exit 1
fi
grep -Fq 'local Server health check failed' "$bad_dir/update.log"
grep -Fq 'Откатено к прежнему состоянию.' "$bad_dir/update.log"
wait_healthy "$old"
test -f "$units/$old"
test ! -L "$units/$old"
test ! -e "$units/$current"
test ! -L "$units/$current"
assert_inactive "$current"
test "$(sha256sum "$units/$old" | cut -d' ' -f1)" = "$old_unit_sha"
test "$(sha256sum "$node" | cut -d' ' -f1)" = "$old_node_sha"
test "$(sha256sum /opt/gptadmin/gptadmin_installed_build.json | cut -d' ' -f1)" = "$old_build_sha"
echo 'ok: failed candidate restored legacy service, previous binary/build, and real health read'

# Now let the ordinary updater migrate the same known-good fixture. An alias
# must point to the sole active service, not start a second process.
env GPTADMIN_AUTO_UPDATE=0 "$cli" --system update --force --pkg-hub "$good"
wait_healthy "$current"
test "$(readlink "$units/$old")" = "$current"
test "$(systemctl show -p MainPID --value "$old")" = \
     "$(systemctl show -p MainPID --value "$current")"
assert_inactive bezhands-client.service
assert_inactive shellmcp.service
echo 'ok: ordinary migration preserves real health read and one Full service under both names'
