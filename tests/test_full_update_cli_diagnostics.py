"""The installed Full acceptance reports bounded CLI failure evidence without private logs."""
import importlib.util
import json
from pathlib import Path

import pytest

SPEC = importlib.util.spec_from_file_location(
    'full_update_fixture', Path(__file__).parent / 'e2e/update/full_updates_itself.py')
fixture = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(fixture)
SOURCE = 'a' * 40
PRIVATE = 'opaque-fixture-text-not-for-output'


def manager_line(source=SOURCE, **fields):
    return json.dumps({'ok': True, 'command': 'update', 'name': 'self-update',
                       'git_commit': source, **fields}).encode()


def test_only_expected_manager_receipt_and_known_warning_codes_are_reported():
    raw = b'private stderr ' + PRIVATE.encode() + b'\n' + manager_line(
        cli_warnings=['/usr/local/bin: Full CLI refresh could not be completed',
                      '/usr/local: CLI directory is not protected; left unchanged',
                      '/usr/local/bin/bezhands: CLI not replaced (Read-only file system)',
                      '/usr/local/bin/gptadmin: foreign entry left unchanged',
                      '/usr/local/bin: unknown ' + PRIVATE,
                      '/unknown/' + PRIVATE + ': CLI directory unavailable (Permission denied)']) + b'\n'
    summary = fixture.summarize_cli_manager_log(raw, 'self-update', SOURCE)
    assert summary == {
        'receipt_matched': True,
        'warnings': [
            {'entry': 'bin', 'reason': 'refresh_failed'},
            {'entry': 'local', 'reason': 'directory_not_protected'},
            {'entry': 'bezhands', 'reason': 'replace_failed', 'error': 'read_only'},
            {'entry': 'gptadmin', 'reason': 'foreign_entry'},
            {'entry': 'bin', 'reason': 'unknown'},
            {'entry': 'unknown', 'reason': 'unknown'},
        ]}
    assert PRIVATE not in json.dumps(summary)
    assert fixture.summarize_cli_manager_log(
        manager_line('b' * 40, cli_warnings=[PRIVATE]), 'self-update', SOURCE
    ) == {'receipt_matched': False, 'warnings': []}


def test_missing_launcher_still_fails_with_sanitized_diagnostic(tmp_path):
    system = fixture.Systemd()
    system.cli = tmp_path / 'usr/local/bin/bezhands'
    system.alias = system.cli.with_name('gptadmin')
    system.cli.parent.mkdir(parents=True)
    system.check = tmp_path / 'last-check.json'
    system.current = tmp_path / 'current'
    system.check.with_name('self-update-last-private.log').write_bytes(
        manager_line(cli_warnings=['/usr/local/bin: Full CLI refresh could not be completed', PRIVATE]))
    with pytest.raises(AssertionError) as failed:
        system.cli_version(1280, SOURCE)
    message = str(failed.value)
    assert 'Full 1280 did not install' in message
    assert 'refresh_failed' in message
    assert 'receipt_matched' in message
    assert 'directories' in message and 'mode' in message and 'read_only' in message
    assert PRIVATE not in message


def test_read_only_host_cli_refresh_helper_is_fenced_and_reports_failure(tmp_path, monkeypatch):
    from types import SimpleNamespace
    import os
    from scripts import gptadmin_node_manage as manager

    bin_dir = tmp_path / 'bin'
    bin_dir.mkdir()
    current = tmp_path / 'current'
    monkeypatch.setattr(manager, 'FULL_CLI_BIN', bin_dir)
    def isolated_statvfs(path):
        assert path == bin_dir
        return SimpleNamespace(f_flag=os.ST_RDONLY)

    monkeypatch.setattr(manager, 'os', SimpleNamespace(statvfs=isolated_statvfs, ST_RDONLY=os.ST_RDONLY))
    layout = SimpleNamespace(cli_bin=bin_dir, current_link=lambda: current)
    calls = []

    class FakeRunner:
        def run(self, argv, timeout=None):
            calls.append((argv, timeout))
            return SimpleNamespace(returncode=1, stdout='not a terminal receipt')

    assert manager.refresh_full_cli(layout, FakeRunner(), SOURCE) == [
        f'{bin_dir}: Full CLI refresh could not be completed']
    argv, timeout = calls[0]
    assert argv[0] == '/usr/bin/systemd-run'
    assert '--property=ProtectSystem=strict' in argv
    assert '--property=ReadWritePaths=/usr/local/bin' in argv
    assert argv[-4:] == [str(current / 'scripts/gptadmin_node_manage.py'),
                        'refresh-cli', '--expected-revision', SOURCE]
    assert timeout == 30 and len(calls) == 1
    assert list(bin_dir.iterdir()) == []
