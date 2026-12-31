"""A full-access connection reaches the same actions from the panel, MCP and the CLI.

docs/ACTION_PARITY.md is the single table. Every action discovered on one surface
must have a row, and the rows that are not ported natively to all three surfaces
only shrink (see the MAX_* limits).
"""
from collections import Counter

import action_parity as ap


def rows():
    table = ap.table()
    assert table and all(len(row) == 6 for row in table), 'every row needs action, web, mcp, cli, status, note'
    assert len({row[0] for row in table}) == len(table), 'duplicate action names'
    return table


def listed():
    found = {surface: set() for surface in ap.SURFACES}
    for row in rows():
        for surface, cell in zip(ap.SURFACES, row[1:4]):
            found[surface].update(token for token in ap.tokens(cell) if token != 'bridge')
    return found


def test_every_action_of_every_surface_has_a_parity_row():
    discovered, named = ap.discovered(), listed()
    for surface in ap.SURFACES:
        actual = discovered[surface]
        written = {ap.path_of(token) for token in named[surface]} if surface == 'web' else named[surface]
        assert not actual - written, f'{surface} actions without a parity row: {sorted(actual - written)}'
        assert not written - actual, f'{surface} tokens that no longer exist: {sorted(written - actual)}'


def test_row_status_matches_its_cells():
    for row in rows():
        assert row[4] == ap.status_of(row), (row[0], row[4], ap.status_of(row))


def test_bridge_cells_are_backed_by_the_generic_calls():
    discovered = ap.discovered()
    for surface, bridge in ap.BRIDGE.items():
        token = ap.path_of(bridge) if surface == 'web' else bridge
        assert token in discovered[surface], f'{surface} bridge {bridge} is not a real action'


def test_not_yet_ported_actions_only_shrink():
    counts = Counter(row[4] for row in rows())
    for status, limit in (('bridge', 55), ('gap', 3), ('local', 6)):
        assert counts[status] <= limit, (status, counts[status], limit, 'port the action natively, then lower the limit')
