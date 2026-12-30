"""The repository was renamed: GitHub redirects the old name, but an updater that
refuses redirects stops there. Code must ask for the repository by its real name."""
import subprocess
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
OLD = 'gptadmin' + '_opensource'
CODE = ('*.py', '*.go', '*.sh', '*.ps1', '*.yml', '*.json', '*.plist', '*.service')


def test_no_code_uses_the_old_repository_name():
    found = subprocess.run(['git', '-c', f'safe.directory={ROOT}', 'grep', '-n', OLD, '--', *CODE, ':!evidence'],
                           cwd=ROOT, capture_output=True, text=True)
    assert found.returncode in (0, 1), found.stderr
    # Each remaining use reads what 1278 or older wrote and has its own removal date.
    allowed = {'cli.py': 1, 'scripts/gptadmin_node_manage.py': 1, 'tests/test_setup_semantics.py': 1}
    uses = {}
    for line in found.stdout.splitlines():
        name = line.split(':', 1)[0]
        uses[name] = uses.get(name, 0) + 1
    assert uses == allowed, found.stdout
    for name in ('cli.py', 'scripts/gptadmin_node_manage.py'):
        lines = (ROOT / name).read_text().splitlines()
        at = next(i for i, line in enumerate(lines) if OLD in line)
        assert any('REMOVE_' 'AFTER(' in line for line in lines[max(0, at - 3):at]), name
