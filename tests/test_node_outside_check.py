"""The outside check of a Full update: a login and a harmless command through the common address.

Real filesystem pointer, real health wait and real rollback of the manager;
the process and network boundaries are fakes.
"""
import io
import json
import pathlib
import tempfile
import unittest
import urllib.error
import urllib.parse
from contextlib import ExitStack, contextmanager
from types import SimpleNamespace
from unittest.mock import patch

from node_update_fixture import staged_update_package
from scripts import gptadmin_node_manage as node

OLD, NEW = 'a' * 40, 'b' * 40
COMMON, LOCAL = 'https://unit.invalid', 'http://unit.invalid'


@contextmanager
def fake_clock():
    """time.monotonic and time.sleep on one hand-turned clock."""
    clock = [0.0]
    with patch.object(node.time, 'monotonic', lambda: clock[0]), \
            patch.object(node.time, 'sleep', lambda seconds: clock.__setitem__(0, clock[0] + seconds)):
        yield clock


class OutsideCheckTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        root = pathlib.Path(self.tmp.name)
        self.layout = node.Layout(opt_root=root, config_root=root / 'config', state_root=root / 'state')
        self.layout.versions_root().mkdir()
        for directory, revision in (('old', OLD), ('new', NEW)):
            (self.layout.opt_root / directory).mkdir()
            (self.layout.opt_root / directory / 'manifest.json').write_text(json.dumps({'git_commit': revision}))
        node.switch_current(self.layout, self.layout.opt_root / 'old')
        node.write_env_file(self.layout.env_file('unit'), {})
        self.refusing = set()  # builds that answer 401 to everything through the common address
        self.refused_logins = 0

    def running(self):
        commit = json.loads((node.current_target(self.layout) / 'manifest.json').read_text())['git_commit']
        return 'new' if commit == NEW else 'old'

    def hub(self, method, url, **kwargs):
        """Healthy on loopback; the builds in `refusing` let nobody in through the common address."""
        path = urllib.parse.urlsplit(url).path
        if path == '/healthz':
            return 200, {'ok': True}
        if path == '/version':
            return 200, {'git_commit': NEW if self.running() == 'new' else OLD}
        if url.startswith(COMMON) and self.running() in self.refusing:
            if path == node.DRAIN_ENDPOINT:
                self.refused_logins += 1
            return 401, {'detail': 'unauthorized'}
        if path == node.DRAIN_ENDPOINT:
            return 200, {'draining': False, 'ready_to_stop': True}
        if path == node.RELAY_CALL_ENDPOINT:
            return 200, {'status': 'completed', 'stdout': kwargs['body']['arguments']['cmd'].split("'")[1]}
        raise AssertionError((method, url))

    def update(self):
        """One real update; returns the faked systemctl and the failure it ended with, if any."""
        def extract(package, arch, target):
            target.mkdir()
            manifest = {'git_commit': NEW, 'build_version': 1}
            (target / 'manifest.json').write_text(json.dumps(manifest))
            return manifest
        args = SimpleNamespace(name='unit', package='unit.tar.gz', wait_secs=1,
                               require_drain=True, expected_revision=OLD)
        with ExitStack() as stack:
            for name, value in (('require_root', None), ('resolve_instance_name', 'unit'),
                                ('read_installed_env', {'PUBLIC_ORIGIN': COMMON, 'SHELL_NAME': 'unit'}),
                                ('read_admin_token', 'unit-only'), ('origin_from_env', LOCAL),
                                ('update_turn', None), ('host_arch', 'amd64'),
                                ('check_disk_floor', None), ('verify_elf_binary', None),
                                ('prepare_update_drain', True)):
                stack.enter_context(patch.object(node, name, return_value=value))
            # Several tries, in a set time: short here so the test is quick.
            for name, value in (('OUTSIDE_CHECK_TIMEOUT_SECS', 0.5), ('OUTSIDE_CHECK_INTERVAL_SECS', 0.05)):
                stack.enter_context(patch.object(node, name, value))
            stack.enter_context(staged_update_package(extract))
            stack.enter_context(patch.object(node, 'http_json', side_effect=self.hub))
            restart = stack.enter_context(patch.object(node, 'systemctl'))
            stack.enter_context(patch('sys.stdout', new_callable=io.StringIO))
            failure = None
            try:
                node.cmd_update(args, self.layout, node.Runner())
            except node.RuntimeFailure as error:
                failure = error
        return restart, failure

    def test_build_green_but_refusing_logins_is_rolled_back(self):
        self.refusing = {'new'}
        restart, failure = self.update()
        self.assertEqual(self.running(), 'old')
        self.assertEqual(restart.call_count, 2)  # the switch and the rollback
        self.assertRegex(str(failure), r'outside check failed: login, command .* rolled back to old')
        self.assertGreaterEqual(self.refused_logins, 3)

    def test_refusal_that_predates_the_update_rolls_nothing_back(self):
        self.refusing = {'old', 'new'}
        restart, failure = self.update()
        self.assertIsNone(failure)
        self.assertEqual(self.running(), 'new')
        restart.assert_called_once()

    def test_build_that_works_from_outside_stays(self):
        restart, failure = self.update()
        self.assertIsNone(failure)
        self.assertEqual(self.running(), 'new')
        restart.assert_called_once()

    def test_common_address_is_the_public_origin_else_the_local_listener(self):
        self.assertEqual(node.common_origin({'HUB_PUBLIC_URL': 'https://b.invalid', 'PUBLIC_ORIGIN': 'https://a.invalid'},
                                            LOCAL), 'https://b.invalid')
        self.assertEqual(node.common_origin({'PUBLIC_ORIGIN': 'https://a.invalid/'}, LOCAL), 'https://a.invalid')
        self.assertEqual(node.common_origin({}, LOCAL), LOCAL)


class OwnCommandTests(unittest.TestCase):
    def probe(self, hub, seconds=5.0):
        """One command probe against `hub` on the fake clock; returns (works, calls)."""
        calls = []

        def answering(method, url, **kwargs):
            calls.append((method, urllib.parse.urlsplit(url).path, kwargs.get('body')))
            return hub(method, url, **kwargs)
        with patch.object(node, 'http_json', side_effect=answering), fake_clock():
            works = node.own_command_works(COMMON, 'unit-only', 'shell:unit', seconds)
        return works, calls

    def test_repeats_with_the_instruction_context_and_reads_the_receipt(self):
        seen = []
        marker = node.secrets.token_hex(8)

        def hub(method, url, **kwargs):
            body = kwargs.get('body') or {}
            seen.append(method)
            if 'cmd' in body.get('arguments', {}):
                if 'context' not in body:
                    return 428, {'context': 'receipt-1', 'instructions': 'Read me first'}
                return 200, {'job_id': 'j1', 'status': 'running'}
            if len(seen) == 3:
                return 404, {'detail': 'task unavailable'}  # not readable yet
            return 200, {'taskId': 'j1', 'status': 'completed', 'result': {'stdout': marker}}
        with patch.object(node.secrets, 'token_hex', return_value=marker):
            works, calls = self.probe(hub)
        self.assertTrue(works)
        self.assertEqual([(method, path) for method, path, _ in calls],
                         [('POST', node.RELAY_CALL_ENDPOINT), ('POST', node.RELAY_CALL_ENDPOINT),
                          ('GET', node.TASK_RECEIPT_ENDPOINT + 'j1'), ('GET', node.TASK_RECEIPT_ENDPOINT + 'j1')])
        self.assertEqual(calls[1][2]['context'], 'receipt-1')
        self.assertEqual(calls[0][2]['arguments'], {'cmd': f"printf 'gptadmin-update-{marker}'"})
        self.assertEqual(calls[0][2]['target'], 'shell:unit')

    def test_failed_or_unreadable_receipt_never_counts_as_working(self):
        marker = node.secrets.token_hex(8)
        running = {'taskId': 'j1', 'status': 'working', 'request': {'cmd': f"printf 'gptadmin-update-{marker}'"}}
        for name, receipt, reads in (('failed', {'taskId': 'j1', 'status': 'failed'}, 1),
                                     # A running task may echo the command it was asked to run.
                                     ('still running with the marker echoed', running, 10),
                                     ('not readable', None, 10)):
            with self.subTest(name=name):
                def hub(method, url, **kwargs):
                    if urllib.parse.urlsplit(url).path == node.RELAY_CALL_ENDPOINT:
                        return 200, {'job_id': 'j1'}
                    return (404, {'detail': 'task unavailable'}) if receipt is None else (200, receipt)
                with patch.object(node.secrets, 'token_hex', return_value=marker):
                    works, calls = self.probe(hub)
                self.assertFalse(works)
                self.assertEqual(sum(method == 'GET' for method, _, _ in calls), reads)

    def test_unreachable_common_address_reads_as_not_working(self):
        with patch.object(node, 'http_json', side_effect=urllib.error.URLError('entry down')):
            self.assertEqual(node.outside_state(COMMON, 'unit-only', 'shell:unit'), {'login': False, 'command': False})


if __name__ == '__main__':
    unittest.main()
