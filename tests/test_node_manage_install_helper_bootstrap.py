"""A clean Full install must create the host helper directory it writes into."""
from pathlib import Path
import sys
from types import SimpleNamespace
from unittest.mock import patch

import pytest

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))
sys.path.insert(0, str(ROOT / 'scripts'))
from scripts import gptadmin_node_manage as manager  # noqa: E402
from test_gptadmin_node_manage import make_package  # noqa: E402


class _StopAfterRefresh(RuntimeError):
    pass


def test_full_install_bootstraps_missing_helper_directory(tmp_path):
    layout = manager.Layout(
        opt_root=tmp_path / 'opt', state_root=tmp_path / 'var',
        config_root=tmp_path / 'etc',
        unit_path=tmp_path / 'etc' / 'systemd' / 'system' / 'gptadmin-node@.service')
    package = make_package(tmp_path, arch=manager.host_arch())
    helpers = tmp_path / 'clean-host' / 'gptadmin'
    args = SimpleNamespace(
        package=str(package), name='fresh', bind='127.0.0.1:19001',
        public_origin=None, node_public_url=None, join_url=None,
        invitation_stdin=False, join_grant=None, join_grant_stdin=False,
        seed_peers=None, admin_password=None, yes=True,
        ordered_role=None, ordered_domain_pubkey=None)
    with patch.object(manager, 'require_root'), \
         patch.object(manager, 'HELPER_INSTALL_DIR', helpers), \
         patch.object(manager, 'check_disk_floor'), \
         patch.object(manager, 'port_is_free', return_value=True), \
         patch.object(manager, 'switch_current', side_effect=_StopAfterRefresh()):
        with pytest.raises(_StopAfterRefresh):
            manager.install_locked(args, layout, manager.Runner())

    assert helpers.is_dir()
    assert helpers.stat().st_mode & 0o777 == 0o755
    for name in ('gptadmin_node_manage.py', 'gptadmin_node_probe.py',
                 'gptadmin_node_autoupdate.py', 'gptadmin_dns_sweb.py'):
        assert (helpers / name).is_file()
