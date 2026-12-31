import os
from pathlib import Path
import shutil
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


@pytest.mark.skipif(not shutil.which("pwsh"), reason="requires PowerShell")
@pytest.mark.parametrize(("culture", "expected"), [
    ("en-US", "Isolated install requires -System and cannot use -User or -Uninstall."),
    ("ru-RU", "Изолированная установка требует -System и не поддерживает -User или -Uninstall."),
    ("fr-FR", "Isolated install requires -System and cannot use -User or -Uninstall."),
])
def test_windows_bootstrap_rejection_uses_ui_language(culture, expected):
    env = {**os.environ, "BEZHANDS_LOCALE_TEST_SCRIPT": str(ROOT / "deploy/install_win.ps1")}
    command = (
        f"[System.Globalization.CultureInfo]::CurrentUICulture = [cultureinfo]'{culture}'; "
        "try { & $env:BEZHANDS_LOCALE_TEST_SCRIPT -Role full -Isolated -User; exit 0 } "
        "catch { [Console]::OutputEncoding = [System.Text.Encoding]::UTF8; "
        "[Console]::Error.WriteLine($_.Exception.Message); exit 2 }"
    )
    result = subprocess.run(
        ["pwsh", "-NoProfile", "-NonInteractive", "-Command", command],
        env=env, capture_output=True, encoding="utf-8", check=False, timeout=30,
    )
    assert result.returncode == 2
    assert result.stdout == ""
    assert result.stderr.strip() == expected
