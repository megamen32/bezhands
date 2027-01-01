from __future__ import annotations

import socket
import subprocess
import sys
from pathlib import Path

import pytest

from scripts.test_gptadmin_node_manage import make_package


@pytest.mark.skipif(sys.platform != 'linux', reason='the Full Node installer is Linux-only')
def test_full_install_bootstraps_missing_helper_directory(tmp_path):
    package = make_package(tmp_path, commit='a' * 40, version=1279)
    manager = Path(__file__).resolve().parents[1] / 'scripts' / 'gptadmin_node_manage.py'
    bootstrap = tmp_path / 'isolated-install.sh'
    with socket.socket() as listener:
        listener.bind(('127.0.0.1', 0))
        port = listener.getsockname()[1]

    bootstrap.write_text(
        '''#!/bin/sh
set -eu
cp /etc/passwd "$4/passwd"
cp /etc/group "$4/group"
mount --make-rprivate /
mount -t tmpfs -o size=1g,mode=755 tmpfs /usr/local
mount -t tmpfs -o size=1g,mode=755 tmpfs /opt
mount -t tmpfs -o size=1g,mode=755 tmpfs /var/lib
mount -t tmpfs -o size=64m,mode=755 tmpfs /etc
cp "$4/passwd" /etc/passwd
cp "$4/group" /etc/group
mkdir -p /etc/systemd/system /etc/gptadmin-node /usr/local/bin /usr/local/lib
test ! -e /usr/local/lib/gptadmin
cat >/usr/local/bin/systemctl <<'SYSTEMCTL'
#!/bin/sh
echo "isolated systemctl: $*" >&2
exit 1
SYSTEMCTL
chmod 755 /usr/local/bin/systemctl
set +e
PATH=/usr/local/bin:/usr/bin:/bin PYTHONDONTWRITEBYTECODE=1 /usr/bin/python3 "$1" install --package "$2" --name clean-node --bind "127.0.0.1:$3" --yes >"$4/command.log" 2>&1
status=$?
set -e
if [ "$status" -ne 4 ] || ! grep -q 'systemctl .* failed' "$4/command.log"; then
  cat "$4/command.log"
  exit 1
fi
test -d /usr/local/lib/gptadmin
test -f /usr/local/lib/gptadmin/gptadmin_node_manage.py
test -f /usr/local/lib/gptadmin/gptadmin_node_probe.py
test -f /usr/local/lib/gptadmin/gptadmin_node_autoupdate.py
test -f /usr/local/lib/gptadmin/gptadmin_dns_sweb.py
grep -qx '# manager payload' /usr/local/lib/gptadmin/gptadmin_node_manage.py
printf '%s\\n' INSTALL_HELPER_BOOTSTRAP_PASS
''',
        encoding='utf-8',
    )
    bootstrap.chmod(0o755)

    result = subprocess.run(
        [
            'sudo',
            '-n',
            'unshare',
            '--mount',
            str(bootstrap),
            str(manager),
            str(package),
            str(port),
            str(tmp_path),
        ],
        text=True,
        capture_output=True,
        timeout=60,
        check=False,
    )

    assert result.returncode == 0, result.stdout + result.stderr
    assert 'INSTALL_HELPER_BOOTSTRAP_PASS' in result.stdout
