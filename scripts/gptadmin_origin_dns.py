#!/usr/bin/env python3
"""DNS-01 hook for SpaceWeb or a locally configured exec provider."""
import json
import os
import shutil
import subprocess
import sys
import time


def records(name, zone, rpc):
    relative = name[:-(len(zone) + 1)]
    response = rpc('info', {'domain': zone})
    rows = response.get('result') if isinstance(response, dict) else None
    if not isinstance(rows, list) or not all(isinstance(row, dict) for row in rows):
        raise ValueError('provider_read_failed')
    return [row for row in rows if row.get('type') == 'TXT'
            and str(row.get('domain', row.get('name', ''))).rstrip('.').lower() == relative]


def spaceweb(action, name, value, zone, rpc, wait_visible):
    current = records(name, zone, rpc)
    matching = [row for row in current if row.get('value') == value]
    other_values = [row.get('value') for row in current if row.get('value') != value]
    if action == 'present':
        if not matching:
            try:
                rpc('editMain', {'domain': zone, 'action': 'add', 'name': name[:-(len(zone) + 1)],
                                 'type': 'TXT', 'value': value, 'prefix': ''})
            except Exception:
                pass
            if not any(row.get('value') == value for row in records(name, zone, rpc)):
                raise RuntimeError('write_unresolved')
        if not wait_visible(name, value):
            raise RuntimeError('txt_not_visible')
        return True
    if action != 'cleanup':
        raise ValueError('invalid_action')
    # SpaceWeb indexes shift; never delete from the index captured before this read.
    current = records(name, zone, rpc)
    matching = [row for row in current if row.get('value') == value]
    if matching:
        row = matching[0]
        index = row.get('index')
        if type(index) not in (int, str) or index == '':
            raise ValueError('record_index_missing')
        # Confirm the indexed row still contains our value immediately before deletion.
        fresh = records(name, zone, rpc)
        moved = [item for item in fresh if item.get('value') == value]
        if not moved:
            raise RuntimeError('record_moved')
        index = moved[0].get('index')
        if type(index) not in (int, str) or index == '':
            raise ValueError('record_index_missing')
        try:
            rpc('editMain', {'domain': zone, 'action': 'delete', 'name': name[:-(len(zone) + 1)],
                             'type': 'TXT', 'value': value, 'prefix': '', 'index': index})
        except Exception:
            pass
    after = records(name, zone, rpc)
    if (any(row.get('value') == value for row in after)
            or not all(any(row.get('value') == other for row in after) for other in other_values)):
        raise RuntimeError('write_unresolved')
    return True


def visible(name, value, zone, timeout=120):
    dig = shutil.which('dig')
    if not dig:
        return False
    ns = subprocess.run([dig, '+short', 'NS', zone], capture_output=True, text=True, timeout=10)
    servers = [line.rstrip('.') for line in ns.stdout.splitlines() if line.strip()]
    if ns.returncode or not servers:
        return False
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        answers = [subprocess.run([dig, '+short', 'TXT', name, '@' + server], capture_output=True,
                                  text=True, timeout=10) for server in servers]
        if all(answer.returncode == 0 and '"' + value + '"' in answer.stdout for answer in answers):
            return True
        time.sleep(2)
    return False


def main():
    if len(sys.argv) != 4 or sys.argv[1] not in ('present', 'cleanup'):
        raise ValueError('usage')
    action, name, value = sys.argv[1:]
    zone = (os.environ.get('GPTADMIN_ORIGIN_TLS_DNS_ZONE')
            or os.environ['GPTADMIN_FRP_DNS_ZONE']).rstrip('.').lower()
    name = name.rstrip('.').lower()
    if not name.endswith('.' + zone) or not name.startswith('_acme-challenge.') or not value:
        raise ValueError('invalid_name_or_value')
    provider = os.environ.get('GPTADMIN_ORIGIN_TLS_DNS_PROVIDER', 'spaceweb')
    if provider == 'exec':
        executable = os.environ['GPTADMIN_ORIGIN_TLS_DNS_EXEC']
        request = json.dumps({'action': action, 'name': name, 'value': value}).encode()
        result = subprocess.run([executable], input=request, capture_output=True, timeout=150,
                                env={'PATH': os.defpath, **{k: v for k, v in os.environ.items()
                                    if k.startswith('GPTADMIN_ORIGIN_TLS_DNS_')}})
        response = json.loads(result.stdout)
        if result.returncode or not isinstance(response, dict) or response.get('ok') is not True:
            raise RuntimeError('exec_provider_failed')
        if action == 'present' and not visible(name, value, zone):
            raise RuntimeError('txt_not_visible')
        return
    if provider != 'spaceweb':
        raise ValueError('unsupported_provider')
    transport = os.environ.get('GPTADMIN_ORIGIN_TLS_DNS_TRANSPORT', '/usr/local/bin/swebmimic')
    credentials = (os.environ.get('GPTADMIN_FRP_DNS_SPACEWEB_CREDENTIALS_FILE')
                   or os.environ.get('GPTADMIN_FRP_DNS_CREDENTIALS_FILE')
                   or os.environ['GPTADMIN_ORIGIN_TLS_DNS_CREDENTIALS_FILE'])

    def rpc(method, params):
        result = subprocess.run([transport, '-single-attempt', '-creds', credentials, '-timeout', '25s',
                                 '-method', method, '-params', json.dumps(params, separators=(',', ':'))],
                                capture_output=True, timeout=28)
        if result.returncode or len(result.stdout) > 4 << 20:
            raise RuntimeError('provider_rpc_failed')
        response = json.loads(result.stdout)
        if not isinstance(response, dict) or response.get('error'):
            raise RuntimeError('provider_rpc_rejected')
        return response

    spaceweb(action, name, value, zone, rpc, lambda n, v: visible(n, v, zone))


if __name__ == '__main__':
    try:
        main()
    except Exception as error:
        print(json.dumps({'ok': False, 'error': type(error).__name__}), flush=True)
        sys.exit(1)
