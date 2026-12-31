from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


def test_installer_role_copy_names_two_components():
    cli = (ROOT / 'cli.py').read_text()
    assert 'full (hub + client)' in cli
    assert 'client (managed by an existing hub)' in cli
    assert 'full (хаб и клиент)' in cli
    assert 'клиент (под управлением существующего хаба)' in cli
    assert 'GPTADMIN_INSTALL_ROLE' in cli
