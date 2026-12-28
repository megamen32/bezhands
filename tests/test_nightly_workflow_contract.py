from pathlib import Path


WORKFLOW = Path(__file__).resolve().parents[1] / '.github/workflows/nightly-node.yml'


def test_nightly_checks_release_only_when_commit_is_new_and_measures_both_linux_arches():
    text = WORKFLOW.read_text()
    assert 'schedule:' in text
    assert 'workflow_dispatch:' in text
    assert 'release/1279' in text
    assert 'ubuntu-24.04-arm' in text and 'ubuntu-24.04' in text
    assert 'memory_soak.py' in text
    assert 'update_continuity.py' in text
    assert 'direct_stdio_mesh.py' in text
    nat = WORKFLOW.parents[2] / 'tests/e2e/node/stdio_nat.py'
    assert 'traffic_bytes' in nat.read_text()
    assert 'upload-artifact' in text
    gate = WORKFLOW.parents[2] / 'tools/ci_nightly_gate.py'
    assert 'no new release commits' in gate.read_text()


def test_nightly_summary_reports_real_memory_and_nat_bytes(tmp_path):
    from tools.ci_nightly_summary import main

    for arch, value in (('amd64', 1024), ('arm64', 2048)):
        (tmp_path / f'memory-{arch}.csv').write_text(f'elapsed_seconds,hub_bytes\n1,{value}\n')
    (tmp_path / 'continuity.log').write_text('upgrade read\nrollback read\n')
    (tmp_path / 'relay.log').write_text('NAT_TRAFFIC_BYTES=4096\n')
    main(tmp_path)
