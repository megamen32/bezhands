"""The launcher follows a verified Full package even under the updater's private umask."""
import hashlib
import io
import json
import os
from pathlib import Path
import stat
import subprocess
import sys
import tarfile

import pytest
from scripts import gptadmin_node_manage as manager


def package(path, build, revision, *, corrupt=False):
    names = manager.FIXED_PACKAGE_FILES | manager.ORDERED_PACKAGE_FILES | {
        manager.PROXY_ROUTE_PACKAGE_FILE, manager.ADMIN_UI_INDEX, 'public/admin/assets/a.js'}
    files = {name: b'\x7fELFfixture' if name.startswith('bin/') else b'fixture' for name in names}
    source = Path(__file__).resolve().parents[1]
    files['cli.py'] = (source / 'cli.py').read_bytes()
    files['scripts/gptadmin_node_manage.py'] = (source / 'scripts/gptadmin_node_manage.py').read_bytes()
    files[manager.ADMIN_UI_INDEX] = b'<script src="/admin/assets/a.js"></script>'
    files[manager.PROXY_ROUTE_PACKAGE_FILE] = (
        '[Unit]\n[Service]\n' + manager.PROXY_ROUTE_PACKAGE_VARIANTS[manager.PROXY_ROUTE_PACKAGE_FILE] + '\n').encode()
    manifest = {'schema': manager.PACKAGE_SCHEMA, 'platform': 'linux', 'arch': manager.host_arch(),
                'git_commit': revision, 'build_version': build, 'source_dirty': False,
                'mesh_core_commit': '3'*40,
                'files': {name: {'size': len(raw), 'sha256': hashlib.sha256(raw).hexdigest()}
                          for name, raw in files.items()}}
    if corrupt:
        files['cli.py'] += b'corrupt'
    with tarfile.open(path, 'w:gz') as archive:
        for name, raw in {**files, 'manifest.json': json.dumps(manifest).encode()}.items():
            member = tarfile.TarInfo(name)
            member.size = len(raw)
            archive.addfile(member, io.BytesIO(raw))
    return path


def mode(path):
    return stat.S_IMODE(path.stat().st_mode)


def stage(layout, archive):
    # The same extraction, promotion and pointer switch used in install/update.
    staging = layout.versions_root() / ('.staging-' + 'a'*24)
    manifest = manager.verify_and_extract(archive, manager.host_arch(), staging, layout=layout)
    manager.verify_elf_binary(staging / 'bin/gptadmin-node')
    final = manager.next_version_dir(layout.versions_root(), manifest['git_commit'])
    staging.rename(final)
    manager.switch_current(layout, final)
    return final


def test_full_cli_follows_public_slots_under_private_updater_umask(tmp_path):
    if not sys.platform.startswith('linux'):
        pytest.skip('Linux Full package')
    layout = manager.Layout(opt_root=tmp_path / 'opt', state_root=tmp_path / 'state',
                            config_root=tmp_path / 'config', unit_path=tmp_path / 'unit',
                            cli_bin=tmp_path / 'bin')
    # The already installed Full has a protected, traversable release root.
    layout.versions_root().mkdir(parents=True, mode=0o755)
    layout.opt_root.chmod(0o755)
    layout.versions_root().chmod(0o755)
    archive_old = package(tmp_path / '1279.tar.gz', 1279, '1'*40)
    archive_new = package(tmp_path / '1280.tar.gz', 1280, '2'*40)
    corrupt = package(tmp_path / 'corrupt.tar.gz', 1281, '4'*40, corrupt=True)
    previous_mask = os.umask(0o022)
    try:
        old = stage(layout, archive_old)
        os.umask(0o077)  # gptadmin_node_autoupdate.py uses exactly this mask.
        private = layout.config_root / 'owner.credential'
        private.parent.mkdir()
        private.write_text('synthetic private data')
        new = stage(layout, archive_new)
        assert manager.refresh_full_cli(layout, manager.Runner(), '2'*40) == []
        assert (layout.cli_bin / 'gptadmin').readlink() == Path('bezhands')
        assert mode(layout.cli_bin) == 0o755
        # Even when run by the package owner on CI, these must be readable/
        # traversable by another ordinary user and never writable by them.
        for slot in (old, new):
            for directory in (slot, slot / 'scripts', slot / 'bin', slot / 'public/admin/assets'):
                assert mode(directory) == 0o755, directory
            assert mode(slot / 'cli.py') == mode(slot / 'manifest.json') == 0o644
        env = {**os.environ, 'HOME': str(tmp_path / 'home'), 'GPTADMIN_HOME': str(tmp_path / 'home/data'),
               'GPTADMIN_INSTALL_MODE': 'user'}
        def cli_version(version):
            for name in ('bezhands', 'gptadmin'):
                output = subprocess.check_output([layout.cli_bin / name, '--user', 'version'], env=env, text=True)
                assert f'BezHands {version}' in output, output
                help_text = subprocess.check_output([layout.cli_bin / name, 'full', '--help'], env=env, text=True)
                assert help_text.startswith('usage: bezhands full'), help_text
        cli_version(1280)
        with pytest.raises(manager.PreflightError, match='fails manifest digest/size verification'):
            stage(layout, corrupt)
        cli_version(1280)
        manager.switch_current(layout, old, expected_revision='2'*40)
        cli_version(1279)
        # Verification-only helper extraction and application secrets stay private.
        partial = tmp_path / 'verify'
        manager.verify_and_extract(archive_new, manager.host_arch(), partial,
                                   only={'scripts/gptadmin_node_manage.py'})
        assert mode(partial) == mode(partial / 'scripts') == 0o700
        assert not (partial / 'manifest.json').exists()
        assert mode(private.parent) == 0o700 and mode(private) == 0o600
        assert private.read_text() == 'synthetic private data'
    finally:
        os.umask(previous_mask)
