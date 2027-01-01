"""Future official publisher receipt contract: no network or publication in tests."""
from pathlib import Path

import yaml


def test_official_workflow_attests_receipt_before_publication():
    workflow = yaml.safe_load(
        Path('.github/workflows/publish-full-release.yml').read_text())
    job = workflow['jobs']['publish']
    assert job['if'] == "github.ref == 'refs/heads/main'"
    assert job['permissions']['id-token'] == 'write'
    assert job['permissions']['attestations'] == 'write'
    steps = job['steps']
    names = [step.get('name') for step in steps]
    prepare = names.index('Prepare exact release provenance receipt')
    attest = names.index('Attest exact release provenance receipt')
    publish = names.index('Publish verified assets without changing latest')
    assert names.index('Assemble and verify all 16 exact-source release bundles') < prepare < attest < publish
    assert steps[attest]['uses'].startswith('actions/attest@')
    assert steps[attest]['with']['subject-path'] == 'build/bezhands-release-matrix.json'
    assert steps[attest]['with']['predicate-path'] == 'build/bezhands-release-provenance.json'
    assert steps[attest]['with']['predicate-type'] == 'https://github.com/megamen32/bezhands/attestations/release-provenance/v1'
    assert '--receipt build/bezhands-release-provenance.json' in steps[publish]['run']


def test_downloaded_inputs_fail_on_digest_mismatch():
    workflow = yaml.safe_load(
        Path('.github/workflows/publish-full-release.yml').read_text())
    job = workflow['jobs']['publish']
    steps = job['steps']
    downloads = [step for step in steps if step.get('uses', '').startswith('actions/download-artifact@')]
    assert len(downloads) == 3
    for step, role, merge in zip(downloads, ('node', 'full', 'desktop'), (True, False, False)):
        assert step['uses'] == 'actions/download-artifact@9000827ccba6bdab643e8b6fd33ac0654aef8333'
        assert step['with']['artifact-ids'] == '${{ needs.preflight.outputs.' + role + '_ids }}'
        assert step['with']['run-id'] == '${{ inputs.ci_run_id }}'
        assert step['with']['merge-multiple'] is merge
        assert job['env']['RECEIPT_' + role.upper() + '_IDS'] == step['with']['artifact-ids']
        assert step['with']['digest-mismatch'] == 'error'
        assert not step.get('continue-on-error', False)

import copy
import json

import pytest

from tools import release_receipt as receipt
from tools import publish_full_release as publisher
from tools import wait_ci_release as ci

SOURCE = "a" * 40
IDENTITY = ci.Identity(receipt.REPOSITORY, receipt.REPOSITORY_ID, SOURCE, 123, 2)
NOW = 1800000000


def context():
    env = {
        "GITHUB_REPOSITORY": receipt.REPOSITORY, "GITHUB_REPOSITORY_ID": str(receipt.REPOSITORY_ID),
        "GITHUB_REF": receipt.REF, "GITHUB_SHA": SOURCE, "GITHUB_WORKFLOW_SHA": SOURCE,
        "GITHUB_WORKFLOW_REF": f"{receipt.REPOSITORY}/{receipt.WORKFLOW}@{receipt.REF}",
        "GITHUB_EVENT_NAME": "workflow_dispatch", "GITHUB_SERVER_URL": "https://github.com",
        "GITHUB_RUN_ID": "456", "GITHUB_RUN_ATTEMPT": "3",
    }
    names = IDENTITY.artifact_names()
    for i, role in enumerate(("node", "full", "desktop"), 1):
        ids = range(i * 100, i * 100 + sum(v == role for v in names.values()))
        env[f"RECEIPT_{role.upper()}_IDS"] = ",".join(str(a) for a in ids)
    return env


def run():
    return {"id": 123, "run_attempt": 2, "head_sha": SOURCE, "path": ci.WORKFLOW_PATH,
            "name": "Public Product CI", "workflow_id": receipt.CI_WORKFLOW_ID, "head_branch": "main", "event": "push",
            "status": "completed", "conclusion": "success",
            **{part: {"id": receipt.REPOSITORY_ID, "full_name": receipt.REPOSITORY}
               for part in ("repository", "head_repository")}}


def rows_for(selected):
    return [{"id": aid, "name": name, "digest": "sha256:" + "b" * 64, "size_in_bytes": 100,
             "expired": False, "expires_at": "2030-01-01T00:00:00Z",
             "workflow_run": {"id": 123, "repository_id": receipt.REPOSITORY_ID,
                              "head_repository_id": receipt.REPOSITORY_ID,
                              "head_branch": "main", "head_sha": SOURCE}}
            for aid, (name, _) in selected.items()]


@pytest.mark.parametrize("route,count", [("withheld", 14), ("published", 10)])
def test_receipt_records_only_actually_downloaded_exact_ci_artifacts(route, count):
    selected = receipt.selected_ids(context(), IDENTITY, route)
    records = receipt.artifact_records(rows_for(selected), selected, IDENTITY, "main", NOW)
    assert len(records) == count
    assert {r["id"] for r in records} == set(selected)
    assert all(r["attempt"] == 2 and r["digest"] == "sha256:" + "b" * 64 for r in records)
    assert ("node" in {r["role"] for r in records}) == (route == "withheld")


@pytest.mark.parametrize("fault", ["wrong id", "wrong attempt", "wrong source", "wrong branch",
                                  "wrong repository", "absent digest", "expired", "expired date",
                                  "missing", "duplicate"])
def test_selected_artifact_metadata_fails_closed(fault):
    selected = receipt.selected_ids(context(), IDENTITY, "withheld")
    rows = rows_for(selected)
    row = rows[0]
    if fault == "wrong id":
        row["id"] = 9999
    elif fault == "wrong attempt":
        row["name"] = row["name"].rsplit("-", 1)[0] + "-1"
    elif fault == "wrong source":
        row["workflow_run"]["head_sha"] = "0" * 40
    elif fault == "wrong branch":
        row["workflow_run"]["head_branch"] = "foreign"
    elif fault == "wrong repository":
        row["workflow_run"]["head_repository_id"] += 1
    elif fault == "absent digest":
        del row["digest"]
    elif fault == "expired":
        row["expired"] = True
    elif fault == "expired date":
        row["expires_at"] = "2020-01-01T00:00:00Z"
    elif fault == "missing":
        rows.pop()
    elif fault == "duplicate":
        rows.append(copy.deepcopy(row))
    with pytest.raises(ValueError):
        receipt.artifact_records(rows, selected, IDENTITY, "main", NOW)


def test_published_node_route_binds_exact_tag_and_assets():
    names = [f"bezhands-full-{pair}.tar.gz{suffix}" for pair in ci.NODE_PAIRS for suffix in ("", ".sha256")]
    local = [{"name": name, "size": 20, "digest": "sha256:" + "c" * 64} for name in names]
    release = {"id": 12, "tag_name": f"node-v1281-{SOURCE[:12]}", "target_commitish": SOURCE,
               "draft": False, "prerelease": False, "published_at": "2027-01-01T00:00:00Z",
               "assets": [{**item, "id": i + 1, "state": "uploaded"} for i, item in enumerate(local)]}
    result = receipt.node_route_record("published", SOURCE, 1281, SOURCE, release, local)
    assert result["kind"] == "published" and result["release_id"] == 12
    assert {a["id"] for a in result["assets"]} == set(range(1, 9))
    for fault in ("tag", "digest", "target", "duplicate"):
        changed = copy.deepcopy(release)
        tag_commit = SOURCE
        if fault == "tag":
            tag_commit = "0" * 40
        elif fault == "digest":
            changed["assets"][0]["digest"] = "sha256:" + "d" * 64
        elif fault == "target":
            changed["target_commitish"] = "0" * 40
        else:
            changed["assets"][1]["id"] = changed["assets"][0]["id"]
        with pytest.raises(ValueError):
            receipt.node_route_record("published", SOURCE, 1281, tag_commit, changed, local)
    with pytest.raises(ValueError):
        receipt.node_route_record("withheld", SOURCE, 1281, SOURCE, release, local)
    assert receipt.node_route_record("withheld", SOURCE, 1281, None, None, []) == {"kind": "withheld"}


def test_only_actual_official_workflow_context_can_produce_receipt():
    env = context()
    assert receipt.runtime_publisher(env, SOURCE)["run_id"] == 456
    for field in ("GITHUB_REPOSITORY_ID", "GITHUB_WORKFLOW_REF", "GITHUB_WORKFLOW_SHA",
                  "GITHUB_REF", "GITHUB_EVENT_NAME", "GITHUB_SHA", "GITHUB_RUN_ATTEMPT"):
        wrong = {**env, field: "foreign"}
        with pytest.raises(ValueError):
            receipt.runtime_publisher(wrong, SOURCE)


def attestation(document, digest):
    base = f"https://github.com/{receipt.REPOSITORY}"
    cert = {
        "issuer": "https://token.actions.githubusercontent.com",
        "sourceRepositoryURI": base, "sourceRepositoryIdentifier": str(receipt.REPOSITORY_ID),
        "sourceRepositoryDigest": SOURCE, "sourceRepositoryRef": receipt.REF,
        "sourceRepositoryVisibilityAtSigning": "public",
        "buildSignerURI": f"{base}/{receipt.WORKFLOW}@{receipt.REF}",
        "buildSignerDigest": SOURCE, "runInvocationURI": f"{base}/actions/runs/456/attempts/3",
        "runnerEnvironment": "github-hosted", "buildTrigger": "workflow_dispatch",
    }
    return [{"verificationResult": {"signature": {"certificate": cert},
        "verifiedTimestamps": [{"type": "Tlog"}],
        "statement": {"predicateType": receipt.PREDICATE_TYPE,
                      "subject": [{"name": "bezhands-release-matrix.json", "digest": {"sha256": digest}}],
                      "predicate": document}}}]


def test_exact_signer_certificate_run_attempt_and_subject_are_required():
    digest = "f" * 64
    document = receipt.build_receipt(IDENTITY, 1281, run(), receipt.runtime_publisher(context(), SOURCE),
                                     [], {"kind": "withheld"}, [{"name": receipt.MATRIX_NAME,
                                     "digest": "sha256:" + digest, "size": 20}], {})
    verified = attestation(document, digest)
    receipt.verify_attestation_result(verified, document, digest)
    for field in ("issuer", "sourceRepositoryIdentifier", "sourceRepositoryDigest", "sourceRepositoryRef",
                  "buildSignerURI", "buildSignerDigest", "runInvocationURI", "runnerEnvironment", "buildTrigger"):
        wrong = copy.deepcopy(verified)
        wrong[0]["verificationResult"]["signature"]["certificate"][field] = "foreign"
        with pytest.raises(ValueError):
            receipt.verify_attestation_result(wrong, document, digest)
    wrong = copy.deepcopy(verified)
    wrong[0]["verificationResult"]["statement"]["predicate"]["node_route"] = {"kind": "published"}
    with pytest.raises(ValueError):
        receipt.verify_attestation_result(wrong, document, digest)
    for wrong_digest in ["0" * 64, ""]:
        with pytest.raises(ValueError):
            receipt.verify_attestation_result(verified, document, wrong_digest)


def test_prepare_receipt_uses_actual_selected_metadata_and_assets(tmp_path, monkeypatch):
    build = tmp_path / "build"
    build.mkdir()
    manifest = build / "manifest.json"
    manifest.write_text(json.dumps({"git_commit": SOURCE, "build_version": 1281}))
    payload = build / "payload.bin"
    payload.write_bytes(b"verified release archive")
    matrix = build / receipt.MATRIX_NAME
    matrix.write_bytes(b"verified release matrix")
    env = context()
    for key, value in env.items():
        monkeypatch.setenv(key, value)
    selected = receipt.selected_ids(env, IDENTITY, "withheld")
    rows = {r["id"]: r for r in rows_for(selected)}

    def github_get(path, timeout):
        if path == f"repos/{receipt.REPOSITORY}/actions/runs/456":
            return publisher_run()
        assert path.startswith(f"repos/{receipt.REPOSITORY}/actions/artifacts/")
        return rows[int(path.rsplit("/", 1)[1])]

    monkeypatch.setattr(ci, "github_get", github_get)
    monkeypatch.setattr(receipt.node, "tag_commit", lambda *args, **kwargs: None)
    monkeypatch.setattr(publisher, "verify_manifest", lambda *args: None)
    monkeypatch.setattr(publisher, "prepared_assets", lambda *args: ([payload, matrix], ""))
    monkeypatch.setattr(publisher, "verify_ci_and_node", lambda *args, **kwargs: {"run": run()})
    monkeypatch.setattr(publisher, "verify_ci_release_artifacts", lambda *args, **kwargs: None)
    def no_mutation(*args, **kwargs):
        raise AssertionError("prepare must never mutate GitHub")
    monkeypatch.setattr(publisher.node, "gh", no_mutation)
    path = build / receipt.NAME
    publisher.prepare_receipt(path, build, SOURCE, "b" * 40, 1281, 123, tmp_path, 2,
                              None, "withheld")
    document = receipt.read(path)
    assert document["release"] == {"tag": "v1281", "commit": SOURCE, "version": 1281}
    assert document["publisher"]["attempt"] == 3 and document["ci"]["attempt"] == 2
    assert len(document["ci_artifacts"]) == 14
    assert document["assets"] == receipt.file_records([payload, matrix])
    assert document["verified_manifest"] == receipt.file_records([manifest])[0]
    payload.write_bytes(b"tampered")
    with pytest.raises(ValueError):
        receipt.validate_assets(document, [payload, matrix])
    path.write_text(path.read_text().replace('"attempt":2', '"attempt": 2', 1))
    with pytest.raises(ValueError):
        receipt.read(path)


def test_official_publisher_without_receipt_never_mutates(monkeypatch, tmp_path):
    from test_full_release_uploads import publisher_fixture, publish
    _, state = publisher_fixture(monkeypatch, tmp_path)
    monkeypatch.setenv("GITHUB_WORKFLOW_REF", f"{receipt.REPOSITORY}/{receipt.WORKFLOW}@{receipt.REF}")
    with pytest.raises(ValueError, match="requires the attested release receipt"):
        publish(tmp_path)
    assert state["calls"] == []



def publisher_run():
    return {"id": 456, "run_attempt": 3, "workflow_id": receipt.PUBLISHER_WORKFLOW_ID,
            "path": receipt.WORKFLOW, "head_branch": "main", "head_sha": SOURCE,
            "event": "workflow_dispatch", "status": "in_progress", "conclusion": None,
            **{part: {"id": receipt.REPOSITORY_ID, "full_name": receipt.REPOSITORY}
               for part in ("repository", "head_repository")}}


@pytest.mark.parametrize("field,value", [("workflow_id", 9), ("run_attempt", 2),
                                         ("id", 1), ("head_sha", "0" * 40),
                                         ("event", "pull_request"), ("head_branch", "foreign")])
def test_actual_publisher_run_must_match_runtime_identity(field, value):
    actual = publisher_run()
    context_identity = receipt.runtime_publisher(context(), SOURCE)
    receipt.validate_publisher_run(actual, context_identity)
    actual[field] = value
    with pytest.raises(ValueError):
        receipt.validate_publisher_run(actual, context_identity)


def test_matrix_attestation_verification_uses_strict_gh_arguments(monkeypatch, tmp_path):
    matrix = tmp_path / receipt.MATRIX_NAME
    matrix.write_bytes(b"published matrix")
    data = receipt.build_receipt(IDENTITY, 1281, run(), receipt.runtime_publisher(context(), SOURCE),
                                 [], {"kind": "withheld"}, receipt.file_records([matrix]), {})
    candidate = tmp_path / receipt.NAME
    receipt.write(candidate, data)
    digest = receipt.node.digest(matrix)

    def verify(*args):
        assert args == ("attestation", "verify", str(matrix), "--repo", receipt.REPOSITORY,
            "--signer-workflow", f"{receipt.REPOSITORY}/{receipt.WORKFLOW}",
            "--signer-digest", SOURCE, "--source-digest", SOURCE, "--source-ref", receipt.REF,
            "--predicate-type", receipt.PREDICATE_TYPE, "--deny-self-hosted-runners", "--format", "json")
        return json.dumps(attestation(data, digest)).encode()

    monkeypatch.setattr(receipt.node, "gh", verify)
    receipt.authenticate(candidate, data, matrix)
    matrix.write_bytes(b"tampered matrix")
    with pytest.raises(ValueError):
        receipt.authenticate(candidate, data, matrix)


def test_attested_predicate_does_not_change_published_asset_set(monkeypatch, tmp_path):
    from test_full_release_uploads import publisher_fixture, publish
    assets, state = publisher_fixture(monkeypatch, tmp_path)
    data = {"schema": receipt.SCHEMA, "assets": receipt.file_records(assets)}
    path = tmp_path / receipt.NAME
    receipt.write(path, data)
    monkeypatch.setattr(publisher, "observed_receipt", lambda *args: data)
    verified = []

    def authenticate(candidate, document, matrix):
        assert candidate == path and document == data and matrix.name == receipt.MATRIX_NAME
        verified.append(len(state["calls"]))
        assert not any(method == "PATCH" for _, method, _ in state["calls"])

    monkeypatch.setattr(receipt, "authenticate", authenticate)
    publish(tmp_path, receipt=path)
    assert verified[0] == 0 and verified[1] > 0
    assert set(state["remote"]) == {asset.name for asset in assets}
    assert receipt.NAME not in state["remote"]
