import os
from pathlib import Path
import subprocess

import pytest

ROOT = Path(__file__).resolve().parents[1]


@pytest.mark.parametrize(("language", "text"), [
    ("en_US.UTF-8", "ERROR: GPTADMIN_INSTALL_ROLE must be full or client"),
    ("ru_RU.UTF-8", "ОШИБКА: GPTADMIN_INSTALL_ROLE должна быть full или client"),
    ("fr_FR.UTF-8", "ERROR: GPTADMIN_INSTALL_ROLE must be full or client"),
])
def test_bootstrap_rejection_uses_system_language(language, text):
    env = {k: v for k, v in os.environ.items() if not k.startswith(("LC_", "GPTADMIN_INSTALL_"))}
    env.update(LANG=language, GPTADMIN_INSTALL_ROLE="unsupported")
    result = subprocess.run(
        ["bash", str(ROOT / "deploy/install.sh")],
        env=env, capture_output=True, encoding="utf-8", check=False, timeout=10,
    )
    assert result.returncode == 2
    assert result.stdout == ""
    assert result.stderr.strip() == text
