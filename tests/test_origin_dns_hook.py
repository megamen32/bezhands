import importlib.util
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location(
    'origin_dns', Path(__file__).parents[1] / 'scripts/gptadmin_origin_dns.py')
origin_dns = importlib.util.module_from_spec(spec)
spec.loader.exec_module(origin_dns)


class SpaceWebTXTTests(unittest.TestCase):
    def test_exec_provider_receives_dns01_contract(self):
        with tempfile.TemporaryDirectory() as temp:
            executable = Path(temp) / 'provider'
            executable.write_text('#!/usr/bin/env python3\nimport json,sys\n'
                                  'r=json.load(sys.stdin)\n'
                                  'assert r == {"action":"cleanup","name":"_acme-challenge.api.example.com","value":"mine"}\n'
                                  'print(json.dumps({"ok":True}))\n')
            executable.chmod(0o755)
            env = {'GPTADMIN_ORIGIN_TLS_DNS_PROVIDER': 'exec',
                   'GPTADMIN_ORIGIN_TLS_DNS_EXEC': str(executable),
                   'GPTADMIN_ORIGIN_TLS_DNS_ZONE': 'example.com'}
            with patch.dict(os.environ, env, clear=True), patch('sys.argv', [
                    'hook', 'cleanup', '_acme-challenge.api.example.com', 'mine']):
                origin_dns.main()

    def test_cleanup_reloads_record_before_deleting_by_index(self):
        rows = [{'domain': '_acme-challenge.api', 'type': 'TXT', 'value': 'mine', 'index': 8},
                {'domain': '_acme-challenge.api', 'type': 'TXT', 'value': 'neighbor', 'index': 9}]
        calls = []

        def rpc(method, params):
            calls.append((method, params))
            if method == 'info':
                if len(calls) == 3:
                    rows[0]['index'] = 18
                return {'result': [dict(row) for row in rows]}
            if params['action'] == 'delete':
                rows[:] = [row for row in rows if row['index'] != params['index']]
            return {'result': True}

        result = origin_dns.spaceweb('cleanup', '_acme-challenge.api.example.com', 'mine',
                                     'example.com', rpc, wait_visible=lambda *_: True)
        self.assertTrue(result)
        self.assertEqual([r['value'] for r in rows], ['neighbor'])
        self.assertEqual([p['index'] for m, p in calls if m == 'editMain'], [18])

    def test_fake_issuer_present_then_cleanup_leaves_neighbor_value(self):
        rows = [{'domain': '_acme-challenge.api', 'type': 'TXT', 'value': 'neighbor', 'index': 2}]

        def rpc(method, params):
            if method == 'info':
                return {'result': [dict(row) for row in rows]}
            if params['action'] == 'add':
                rows.append({'domain': params['name'], 'type': 'TXT', 'value': params['value'], 'index': 3})
            else:
                rows[:] = [row for row in rows if row['index'] != params['index']]
            return {'result': True}

        name = '_acme-challenge.api.example.com'
        self.assertTrue(origin_dns.spaceweb('present', name, 'issued-value', 'example.com',
                                            rpc, wait_visible=lambda *_: True))
        self.assertTrue(origin_dns.spaceweb('cleanup', name, 'issued-value', 'example.com',
                                            rpc, wait_visible=lambda *_: True))
        self.assertEqual([row['value'] for row in rows], ['neighbor'])

    def test_present_concurrent_same_name_keeps_both_values(self):
        rows = []
        writes = []

        def rpc(method, params):
            if method == 'info':
                return {'result': [dict(row) for row in rows]}
            writes.append(params['value'])
            rows.append({'domain': '_acme-challenge.api', 'type': 'TXT',
                         'value': params['value'], 'index': len(rows) + 1})
            return {'result': True}

        self.assertTrue(origin_dns.spaceweb('present', '_acme-challenge.api.example.com', 'mine',
                                            'example.com', rpc, wait_visible=lambda *_: True))
        self.assertTrue(origin_dns.spaceweb('present', '_acme-challenge.api.example.com', 'neighbor',
                                            'example.com', rpc, wait_visible=lambda *_: True))
        self.assertEqual([row['value'] for row in rows], ['mine', 'neighbor'])

    def test_lost_add_response_is_reconciled_without_second_write(self):
        rows = []
        writes = []

        def rpc(method, params):
            if method == 'info':
                return {'result': [dict(row) for row in rows]}
            writes.append(params)
            rows.append({'domain': '_acme-challenge.api', 'type': 'TXT', 'value': 'mine', 'index': 3})
            raise TimeoutError()

        self.assertTrue(origin_dns.spaceweb('present', '_acme-challenge.api.example.com', 'mine',
                                            'example.com', rpc, wait_visible=lambda *_: True))
        self.assertEqual(len(writes), 1)


if __name__ == '__main__':
    unittest.main()
