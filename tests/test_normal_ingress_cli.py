from pathlib import Path
import subprocess
import sys


def test_normal_handoff_offers_remote_nginx_scenario():
    script = Path(__file__).parent / 'e2e' / 'node' / 'update_continuity.py'
    result = subprocess.run([sys.executable, '-B', str(script), '--help'],
                            capture_output=True, text=True, timeout=10)
    assert result.returncode == 0, result.stderr
    assert '--remote-ingress' in result.stdout


