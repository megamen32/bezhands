"""Static discovery of the three owner-facing surfaces and the parity table parser.

Web: every admin API path the panel source names. MCP: the Hub tools recorded in
docs/operation-surfaces.tsv (kept equal to the live catalog by
test_operation_inventory). CLI: the commands recorded in the same inventory.
"""
import csv
import re
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
INVENTORY = ROOT / 'docs/operation-surfaces.tsv'
TABLE = ROOT / 'docs/ACTION_PARITY.md'
HUB_SCOPES = frozenset({'hub', 'control:hub', 'root', 'optional:webhooks'})
WEB_LITERAL = re.compile(r'[`"\'](/(?:admin/api|webhook-)[^`"\'\s]*)[`"\']')
# `"/admin/api/tasks/" + id + "/cancel"`: an identifier is one path hole.
WEB_CONCAT = re.compile(r'\s*\+\s*(?:[\w.]+(?:\([^()]*\))?\s*\+\s*[`"\']([^`"\'\s]*)[`"\']|[\w.]+(?:\([^()]*\))?)')
SURFACES = ('web', 'mcp', 'cli')
# The generic call each surface has for actions it did not port natively.
BRIDGE = {'web': 'POST /admin/api/mcp/tool', 'mcp': 'admin_api', 'cli': 'full api'}


def normalize_path(literal):
    literal = re.sub(r'\$\{[^}]*\}', '{}', literal.split('?')[0])
    return literal.rstrip('/') or literal


def _chained(text, literal):
    path, position = literal.group(1), literal.end()
    while (step := WEB_CONCAT.match(text, position)):
        path += '{}' + step.group(1) if step.group(1) is not None else '{}'
        position = step.end()
    return path


def web_paths():
    found = set()
    for path in sorted((ROOT / 'admin-ui/src').rglob('*')):
        if path.suffix in ('.ts', '.tsx') and '.test.' not in path.name:
            found.update(normalize_path(_chained(text, literal)) for text in [path.read_text(encoding='utf-8')]
                         for literal in WEB_LITERAL.finditer(text))
    return found


def operations(surface, scopes=None):
    with INVENTORY.open(encoding='utf-8', newline='') as stream:
        return {row[2] for row in csv.reader(stream, delimiter='\t')
                if row and row[0] == surface and (scopes is None or row[1] in scopes)}


def mcp_operations():
    return operations('MCP', HUB_SCOPES)


def discovered():
    return {'web': web_paths(), 'mcp': mcp_operations(), 'cli': operations('CLI')}


def tokens(cell):
    return [] if cell == '-' else [token.strip() for token in cell.split(';') if token.strip()]


def path_of(token):
    return token.split(' ', 1)[1] if ' ' in token else token


def table():
    """Rows of the parity table as [action, web, mcp, cli, status, note]."""
    rows, active = [], False
    for line in TABLE.read_text(encoding='utf-8').splitlines():
        if line.startswith('| action '):
            active = True
        elif active:
            if not line.startswith('|'):
                break
            if not line.startswith('|---'):
                rows.append([cell.strip().replace('\\|', '|') for cell in re.split(r'(?<!\\)\|', line)[1:-1]])
    return rows


def status_of(row):
    """The status a row's cells imply; the declared status must equal it."""
    filled = {surface: cell for surface, cell in zip(SURFACES, row[1:4]) if cell != '-'}
    if len(filled) == 1 and next(iter(filled.values())) == BRIDGE[next(iter(filled))]:
        return 'generic'
    if not filled.keys() & {'web', 'mcp'}:
        return 'local' if set(filled) == {'cli'} else 'gap'
    if len(filled) != len(SURFACES):
        return 'gap'
    return 'bridge' if any('bridge' in tokens(cell) for cell in filled.values()) else 'native'
