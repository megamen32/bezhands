"""Durable, attested receipt of the actual inputs to an official full release."""
from __future__ import annotations

import json
import re
import time
from datetime import datetime
from pathlib import Path

try:
    from . import publish_node_release as node
    from . import wait_ci_release as ci
except ImportError:
    import publish_node_release as node
    import wait_ci_release as ci

SCHEMA = "bezhands.release-provenance/v1"
NAME = "bezhands-release-provenance.json"
REPOSITORY = "megamen32/bezhands"
REPOSITORY_ID = 1235588595
WORKFLOW = ".github/workflows/publish-full-release.yml"
PUBLISHER_WORKFLOW_ID = 407620373
CI_WORKFLOW_ID = 381556670
REF = "refs/heads/main"
MATRIX_NAME = "bezhands-release-matrix.json"
PREDICATE_TYPE = f"https://github.com/{REPOSITORY}/attestations/release-provenance/v1"
SHA_RE = re.compile(r"[0-9a-f]{40}")
DIGEST_RE = re.compile(r"sha256:[0-9a-f]{64}")


def require(condition, message):
    if not condition:
        raise ValueError(message)


def positive(value):
    return type(value) is int and value > 0


def runtime_publisher(env, source):
    """The actual workflow identity, not a caller-supplied signer."""
    required = {
        "GITHUB_REPOSITORY": REPOSITORY, "GITHUB_REPOSITORY_ID": str(REPOSITORY_ID),
        "GITHUB_REF": REF, "GITHUB_SHA": source, "GITHUB_WORKFLOW_SHA": source,
        "GITHUB_WORKFLOW_REF": f"{REPOSITORY}/{WORKFLOW}@{REF}",
        "GITHUB_EVENT_NAME": "workflow_dispatch", "GITHUB_SERVER_URL": "https://github.com",
    }
    require(SHA_RE.fullmatch(source) and all(env.get(k) == v for k, v in required.items()),
            "receipt requires exact official public-main publisher")
    run, attempt = env.get("GITHUB_RUN_ID", ""), env.get("GITHUB_RUN_ATTEMPT", "")
    require(re.fullmatch(r"[1-9][0-9]*", run) and re.fullmatch(r"[1-9][0-9]*", attempt),
            "invalid publisher run identity")
    return {"workflow": WORKFLOW, "workflow_id": PUBLISHER_WORKFLOW_ID,
            "ref": REF, "commit": source, "run_id": int(run), "attempt": int(attempt)}


def validate_publisher_run(run, publisher):
    expected = {"id": publisher["run_id"], "run_attempt": publisher["attempt"],
                "workflow_id": PUBLISHER_WORKFLOW_ID, "path": WORKFLOW,
                "head_branch": "main", "head_sha": publisher["commit"],
                "event": "workflow_dispatch", "status": "in_progress", "conclusion": None}
    require(all(run.get(k) == v for k, v in expected.items()) and all(
        (run.get(field) or {}).get("id") == REPOSITORY_ID
        and (run.get(field) or {}).get("full_name") == REPOSITORY
        for field in ("repository", "head_repository")),
        "receipt publisher is not the exact running official workflow")


def selected_ids(env, identity, route):
    require(route in ("withheld", "published"), "invalid Node route")
    groups = ("node", "full", "desktop") if route == "withheld" else ("full", "desktop")
    names = identity.artifact_names()
    wanted = {}
    for kind in groups:
        raw = env.get(f"RECEIPT_{kind.upper()}_IDS", "")
        require(re.fullmatch(r"[1-9][0-9]*(?:,[1-9][0-9]*)*", raw), "invalid selected artifact IDs")
        ids = [int(value) for value in raw.split(",")]
        expected = sorted(name for name, role in names.items() if role == kind)
        require(len(ids) == len(expected), "incomplete selected artifact IDs")
        for artifact_id, name in zip(ids, expected):
            require(artifact_id not in wanted, "duplicated selected artifact ID")
            wanted[artifact_id] = (name, kind)
    return wanted


def artifact_records(rows, selected, identity, branch, now):
    """Validate metadata for the exact IDs passed to download-artifact."""
    result = []
    seen = set()
    for row in rows:
        artifact_id = row.get("id")
        require(positive(artifact_id) and artifact_id in selected and artifact_id not in seen,
                "unexpected or duplicated input artifact")
        name, role = selected[artifact_id]
        owner = row.get("workflow_run") or {}
        expected = {"id": identity.run_id, "repository_id": identity.repository_id,
                    "head_repository_id": identity.repository_id, "head_branch": branch,
                    "head_sha": identity.source}
        require(row.get("name") == name and all(owner.get(k) == v for k, v in expected.items()),
                "input artifact identity or true attempt differs")
        digest, size = row.get("digest", ""), row.get("size_in_bytes")
        require(isinstance(digest, str) and DIGEST_RE.fullmatch(digest) and positive(size),
                "input artifact digest or size absent")
        require(row.get("expired") is False, "input artifact expired before attestation")
        try:
            expiry = datetime.fromisoformat(row["expires_at"].replace("Z", "+00:00"))
            require(expiry.tzinfo is not None and expiry.timestamp() > now,
                    "input artifact expired before attestation")
        except (KeyError, TypeError, AttributeError) as error:
            raise ValueError("invalid input artifact expiry") from error
        seen.add(artifact_id)
        result.append({"id": artifact_id, "name": name, "role": role,
                       "attempt": identity.attempt, "digest": digest, "size": size})
    require(seen == set(selected), "incomplete selected artifact metadata")
    return sorted(result, key=lambda row: row["name"])


def file_records(paths):
    records = []
    names = set()
    for path in paths:
        path = Path(path)
        require(path.name not in names and path.name != NAME and not path.is_symlink() and path.is_file(),
                "invalid or duplicated final asset")
        size = path.stat().st_size
        require(positive(size), "empty final asset")
        records.append({"name": path.name, "size": size, "digest": "sha256:" + node.digest(path)})
        names.add(path.name)
    return sorted(records, key=lambda row: row["name"])


def node_route_record(route, source, version, tag_commit, release, files):
    tag = f"node-v{version}-{source[:12]}"
    if route == "withheld":
        require(tag_commit is None and release is None and not files, "withheld Node route has a published release")
        return {"kind": "withheld"}
    require(route == "published" and tag_commit == source and isinstance(release, dict),
            "published Node route lacks exact tag")
    require(release.get("tag_name") == tag and release.get("target_commitish") == source
            and release.get("draft") is False
            and release.get("prerelease") is False and positive(release.get("id"))
            and bool(release.get("published_at")), "published Node release identity differs")
    expected = {p["name"]: p for p in files}
    names = {f"bezhands-full-{pair}.tar.gz{suffix}" for pair in ci.NODE_PAIRS for suffix in ("", ".sha256")}
    require(set(expected) == names and len(files) == len(names), "incomplete local Node package set")
    assets, seen, ids = [], set(), set()
    for row in release.get("assets", []):
        name, asset_id = row.get("name"), row.get("id")
        require(name in expected and name not in seen and positive(asset_id) and asset_id not in ids,
                "unexpected or duplicated published Node asset")
        want = expected[name]
        require(row.get("state") == "uploaded" and row.get("size") == want["size"]
                and row.get("digest") == want["digest"], "published Node asset differs from downloaded bytes")
        seen.add(name)
        ids.add(asset_id)
        assets.append({**want, "id": asset_id})
    require(seen == names, "incomplete published Node asset set")
    return {"kind": "published", "tag": tag, "commit": source, "release_id": release["id"],
            "assets": sorted(assets, key=lambda row: row["name"])}


def build_receipt(identity, version, run, publisher, inputs, route_record, assets, manifest):
    ci.validate_run(run, identity)
    require(run.get("status") == "completed" and run.get("conclusion") == "success"
            and run.get("workflow_id") == CI_WORKFLOW_ID
            and ci.eligible_full_ci_ref(run["event"], run["head_branch"], version),
            "receipt requires successful exact product CI")
    return {
        "schema": SCHEMA, "repository": {"name": identity.repository, "id": identity.repository_id},
        "release": {"tag": f"v{version}", "commit": identity.source, "version": version},
        "ci": {"workflow": ci.WORKFLOW_PATH, "workflow_id": CI_WORKFLOW_ID,
               "run_id": identity.run_id, "attempt": identity.attempt,
               "event": run["event"], "branch": run["head_branch"]},
        "publisher": publisher, "node_route": route_record, "ci_artifacts": inputs,
        "assets": assets, "verified_manifest": manifest,
    }


def observe(identity, version, run, route, assets, manifest, node_dir, env, *, now=None):
    """Read immutable metadata before expiry; no GitHub mutations."""
    publisher = runtime_publisher(env, identity.source)
    validate_publisher_run(ci.github_get(
        f"repos/{identity.repository}/actions/runs/{publisher['run_id']}", 30), publisher)
    ci.validate_run(run, identity)
    selected = selected_ids(env, identity, route)
    rows = node.parallel_reads({
        key: (lambda key=key: ci.github_get(
            f"repos/{identity.repository}/actions/artifacts/{key}", 30))
        for key in selected})
    inputs = artifact_records(rows.values(), selected, identity, run["head_branch"],
                              time.time() if now is None else now)
    tag = f"node-v{version}-{identity.source[:12]}"
    tag_sha = node.tag_commit(identity.repository, tag, allow_missing=True)
    release, files = None, []
    if route == "published":
        release = ci.github_get(f"repos/{identity.repository}/releases/tags/{tag}", 30)
        files = file_records([node_dir / f"bezhands-full-{pair}.tar.gz{suffix}"
                              for pair in ci.NODE_PAIRS for suffix in ("", ".sha256")])
    route_record = node_route_record(route, identity.source, version, tag_sha, release, files)
    final_assets = file_records(assets)
    require(any(item["name"] == MATRIX_NAME for item in final_assets),
            "release matrix is not a verified final asset")
    return build_receipt(identity, version, run, publisher, inputs, route_record,
                         final_assets, file_records([manifest])[0])


def encoded(receipt):
    return (json.dumps(receipt, sort_keys=True, separators=(",", ":")) + "\n").encode()


def write(path, receipt):
    data = encoded(receipt)
    require(path.name == NAME and not path.is_symlink() and len(data) <= 64 * 1024,
            "receipt has wrong name, is a link or exceeds its size bound")
    with path.open("xb") as stream:
        stream.write(data)


def read(path):
    require(path.name == NAME and not path.is_symlink() and path.is_file()
            and 0 < path.stat().st_size <= 64 * 1024, "invalid bounded release receipt")
    with path.open("rb") as stream:
        raw = stream.read(64 * 1024 + 1)
    require(len(raw) <= 64 * 1024, "receipt exceeds its size bound")
    receipt = json.loads(raw)
    require(isinstance(receipt, dict) and receipt.get("schema") == SCHEMA
            and encoded(receipt) == raw, "release receipt is not canonical")
    return receipt


def verify_attestation_result(results, receipt, digest):
    """Only verified certificate claims, never unsigned or user-controlled predicate run IDs."""
    repo, release, publisher = receipt["repository"], receipt["release"], receipt["publisher"]
    require(repo == {"name": REPOSITORY, "id": REPOSITORY_ID}
            and SHA_RE.fullmatch(release["commit"]) and positive(release["version"])
            and release["tag"] == f"v{release['version']}"
            and publisher["workflow"] == WORKFLOW and publisher["workflow_id"] == PUBLISHER_WORKFLOW_ID
            and publisher["ref"] == REF
            and publisher["commit"] == release["commit"]
            and positive(publisher["run_id"]) and positive(publisher["attempt"]),
            "invalid receipt repository, source or publisher")
    matrices = [item for item in receipt["assets"] if item["name"] == MATRIX_NAME]
    require(len(matrices) == 1 and matrices[0]["digest"] == "sha256:" + digest,
            "receipt does not bind the matrix subject digest")
    base = f"https://github.com/{repo['name']}"
    signer = f"{base}/{WORKFLOW}@{REF}"
    invocation = f"{base}/actions/runs/{publisher['run_id']}/attempts/{publisher['attempt']}"
    expected = {"issuer": "https://token.actions.githubusercontent.com",
                "sourceRepositoryURI": base, "sourceRepositoryIdentifier": str(repo["id"]),
                "sourceRepositoryDigest": release["commit"], "sourceRepositoryRef": REF,
                "sourceRepositoryVisibilityAtSigning": "public",
                "buildSignerURI": signer, "buildSignerDigest": release["commit"],
                "runInvocationURI": invocation, "runnerEnvironment": "github-hosted",
                "buildTrigger": "workflow_dispatch"}
    require(isinstance(results, list) and bool(results), "no cryptographically verified receipt attestation")
    for result in results:
        verified = result.get("verificationResult") or {}
        cert = (verified.get("signature") or {}).get("certificate") or {}
        statement = verified.get("statement") or {}
        subjects = statement.get("subject") or []
        if (all(cert.get(k) == v for k, v in expected.items())
                and statement.get("predicateType") == PREDICATE_TYPE
                and len(subjects) == 1
                and str(subjects[0].get("name", "")).rsplit("/", 1)[-1] == MATRIX_NAME
                and (subjects[0].get("digest") or {}).get("sha256") == digest
                and statement.get("predicate") == receipt
                and verified.get("verifiedTimestamps")):
            return
    raise ValueError("receipt attestation signer, source, run/attempt or digest differs")


def authenticate(path, receipt, matrix):
    require(read(path) == receipt, "release receipt bytes changed")
    require(matrix.name == MATRIX_NAME and file_records([matrix])[0] in receipt["assets"],
            "release matrix subject differs from receipt")
    source = receipt["release"]["commit"]
    result = json.loads(node.gh(
        "attestation", "verify", str(matrix), "--repo", REPOSITORY,
        "--signer-workflow", f"{REPOSITORY}/{WORKFLOW}", "--signer-digest", source,
        "--source-digest", source, "--source-ref", REF, "--predicate-type", PREDICATE_TYPE,
        "--deny-self-hosted-runners", "--format", "json"))
    verify_attestation_result(result, receipt, node.digest(matrix))


def validate_assets(receipt, assets):
    require(receipt["assets"] == file_records(assets),
            "final release assets differ from attested receipt")
