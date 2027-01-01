# Explicit auth continuity

This slice transfers existing credentials to another unified node. It does not
elect a primary or promote a reader automatically.

The Hub binary defaults `GPTADMIN_AUTH_MODE` to `legacy`, preserving the
previous file layout and behavior. Fresh per-user Full setup writes `writer`
when no mode was specified so the panel can revoke connections without a mesh.
Setup does not change the mode of an existing installation. `writer` and
`reader` both require the unified node's pinned local executor identity.

- Writer: auth issuance, registration, rotation, revocation and profile changes
  remain available through the existing APIs and MCP management tools.
- Reader: existing credentials can execute locally. Authority mutations are
  rejected, including OAuth registration/authorization-code exchange/refresh
  and calls through MCP management wrappers.
- Reader bootstrap requires `GPTADMIN_AUTH_SOURCE_ID` equal to the writer's
  existing `server_id` from `shellmcp_identity.json`. This is a public identity,
  not a new credential.
- `GPTADMIN_AUTH_SNAPSHOT_MAX_BYTES` defaults to 262144 (256 KiB); the maximum
  is 10485760 (10 MiB). Existing per-store limits also apply. Oversized bundles
  are rejected whole, without trimming credentials or revocations.

Provision the existing OAuth signing secret, key ID, logical `PUBLIC_ORIGIN`
and `MCP_RESOURCE` separately. Physical listener addresses can differ from the
logical issuer/resource. Neither signing secrets nor CTL credentials travel in
snapshots. Node private identity, jobs, registry, audit and command history are
also excluded. Profile-referenced instruction sets must already exist locally.

An ordered network announces its rights under one source id, that of its first
coordinator. Members remember it at enrollment and refuse any other id. A
successor receives the id together with the rights and goes on announcing it, so
members, bearer proofs and snapshot digests stay valid; `/healthz` still
identifies the physical coordinator. Nothing has to be configured. A voter keeps
the id as `control_source` in `auth-continuity/state.json` and follows the
elected coordinator even when its own `GPTADMIN_AUTH_SOURCE_ID` is older. It
takes rights under an unknown id only when that coordinator states the same
generation and digest over the signed mesh.

`GPTADMIN_LEGACY_MEMBER_CONTROL_SOURCE_ID` is read once more by 1.2.7.9, on a
node that led with it under 1.2.7.8. After that it can be removed.

## Owner API

Both endpoints require `Authorization: Bearer <existing CTL_TOKEN>` for that
node. An ordinary managed client or delegated admin cannot use these endpoints.
Responses use `Cache-Control: no-store`; bundles contain private token-store
values and must use the owner's existing trusted transport.

`POST /admin/api/auth-snapshot/export` on the writer returns:

```json
{
  "version": 1,
  "writer_id": "existing-node-server-id",
  "generation": 2,
  "tokens": {"tokens": {}},
  "clients": {"clients": {}},
  "profiles": null
}
```

The actual bundle includes the existing managed token and OAuth registration
records. `profiles: null` explicitly declares the optional profile store absent;
omitting the field is invalid. Export advances and persists the generation.

`POST /admin/api/auth-snapshot/apply` on the reader takes that entire JSON body.
Success returns `ok`, `writer_id` and `generation`. Foreign writers and
generations less than or equal to the last applied generation return 409.
Oversized request bodies return 413. The writer cannot apply an incoming bundle.

## Persistence and handoff

Enabled nodes use the existing store formats under
`<config-dir>/auth-continuity/slot-0/` and `slot-1/`. The active slot is selected
by an atomically written `auth-continuity/state.json`. At most two generation
slots are created. Original legacy files are preserved but are no longer the
active stores while this mode is enabled.

Starting legacy mode with a retained generation fences that generation before
serving requests, even if no legacy credentials are changed. A direct return
to writer mode is refused. Keep the current authority available; start the
target as a reader and apply a newer snapshot from its pinned source before
promotion. Neither store is automatically adopted. If the source cannot
produce a newer generation, keep serving legacy until an explicit authority
transfer is arranged. This guard cannot detect legacy runs on older binaries.

Apply writes a durable pending marker, writes the inactive slot through the
existing file locks and atomic writers, then commits the manifest and switches
the active stores. Authentication/admission and authority mutations are excluded
during this operation. Size-bounded request bodies are read before taking
either generation lock, so incomplete client input cannot block auth sync.
An admitted execution keeps its captured claims/profile
and releases the gate before executor or peer waits. Revocation does not cancel
already accepted commands, but new requests use the applied generation. An
interrupted apply remains fail-closed after restart; repair the cause and retry
the newer bundle using the owner endpoint. Missing mandatory files, unexpected
optional files and modified reader-generation contents cannot silently become
empty/default authorization state. Health and the local executor queue remain
available for bootstrap and receipt delivery.

After stopping or otherwise fencing the old writer, the owner can explicitly
restart a seeded reader with `GPTADMIN_AUTH_MODE=writer`. It keeps the imported
credentials and generation, and uses its own existing node identity for future
exports. A returning old node must be configured and synchronized as a reader
before it receives authority again. Starting two writers is not made safe by
this slice; there is no quorum, lease, partition-freshness guarantee or automatic
handoff. Authority changes are visible remotely only after successful apply.

OAuth refresh credentials remain single-use and survive restarts. Already
issued access JWTs retain their existing expiry behavior; this slice does not
add immediate access-JWT revocation. Unredeemed authorization codes remain
process-local and are not included in snapshots.

## Real acceptance

```sh
python3 tests/e2e/node/auth_run.py /absolute/path/to/candidate/gptadmin-node
```

The canary starts two real binaries with separate config directories and CTL
credentials. It issues an ordinary `role=client` token through the owner API,
performs real OAuth registration, password authorization, PKCE and Basic code
exchange with `offline_access`, and executes commands through B's `/mcp` using
those credentials. It repeats after B restart, verifies managed-token revocation
after resync and restart. A five-second synchronous command remains running
while a revocation snapshot applies and the next request is denied within two
seconds. The canary then stops A, explicitly restarts B as writer, and verifies
Basic refresh, a new JWT command and rejection of the old refresh credential
across another restart. CTL credentials are used only for provisioning/control.
