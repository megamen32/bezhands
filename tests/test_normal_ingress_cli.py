from pathlib import Path
import subprocess
import sys


def test_normal_handoff_offers_remote_nginx_scenario():
    script = Path(__file__).parent / 'e2e' / 'node' / 'update_continuity.py'
    result = subprocess.run([sys.executable, '-B', str(script), '--help'],
                            capture_output=True, text=True, timeout=10)
    assert result.returncode == 0, result.stderr
    assert '--remote-ingress' in result.stdout




def test_normal_handoff_offers_alternate_route_preflight():
    script = Path(__file__).parent / 'e2e' / 'node' / 'update_continuity.py'
    result = subprocess.run([sys.executable, '-B', str(script), '--help'],
                            capture_output=True, text=True, timeout=10)
    assert result.returncode == 0, result.stderr
    assert '--alternate-preflight' in result.stdout
    refused = subprocess.run([sys.executable, '-B', str(script), 'pkg', '--alternate-preflight'],
                             capture_output=True, text=True, timeout=10)
    assert refused.returncode == 2 and '--alternate-preflight requires --remote-ingress' in refused.stderr
