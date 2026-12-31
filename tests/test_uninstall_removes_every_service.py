"""`bezhands uninstall` removes every service the installer created: the search service too.

A stranger who uninstalls must get the machine back; a service left running from a deleted
program is not that."""
import os
from pathlib import Path
import subprocess
import sys

import pytest

CLI = Path(__file__).resolve().parents[1] / 'cli.py'
UNITS = ('gptadmin-hub.service', 'shellmcp.service', 'gptadmin-grepmesh-mcp.service')


def uninstall(tmp_path):
    """A user installation whose unit files exist; returns what systemctl was asked and which unit files are left."""
    home, tools = tmp_path / 'home', tmp_path / 'bin'
    units = home / '.config/systemd/user'
    units.mkdir(parents=True)
    for name in UNITS:
        (units / name).write_text('[Service]\nExecStart=/bin/true\n')
    asked = tmp_path / 'systemctl.log'
    tools.mkdir()
    fake = tools / 'systemctl'
    fake.write_text(f'#!/bin/sh\necho "$*" >> {asked}\nexit 0\n')
    fake.chmod(0o755)
    env = {'PATH': f"{tools}:{os.environ['PATH']}", 'HOME': str(home), 'NO_COLOR': '1',
           'GPTADMIN_INSTALL_MODE': 'user', 'LANG': 'C.UTF-8'}
    result = subprocess.run([sys.executable, str(CLI), 'uninstall'], env=env, cwd=tmp_path,
                            capture_output=True, text=True, timeout=60)
    assert result.returncode == 0, result.stderr
    return asked.read_text(), sorted(path.name for path in units.iterdir())


@pytest.mark.skipif(sys.platform != 'linux', reason='systemd layout')
def test_uninstall_stops_and_removes_the_search_service_like_the_others(tmp_path):
    asked, left = uninstall(tmp_path)
    assert all(f'disable --now {name}' in asked for name in UNITS)
    assert left == []
