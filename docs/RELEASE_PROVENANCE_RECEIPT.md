# Durable full-release provenance receipt (v1)

The exact official public-main publisher may attest the already published
`bezhands-release-matrix.json` subject with a custom predicate:
`https://github.com/megamen32/bezhands/attestations/release-provenance/v1`.
The predicate is the canonical `bezhands.release-provenance/v1` receipt, not a
new release asset. Existing exact asset-set reconciliation is unchanged.
The JSON is constructed locally after all downloaded-input, assembled-manifest,
Node and desktop checks; the official pinned GitHub attestation action signs
it, and the publisher cryptographically verifies it before its first release
mutation and again before making the checked draft public. The publisher does
not accept digest-mismatch warnings on its downloaded CI archives.

Receipt fields: canonical public repository name and numeric ID; stable
version/tag/commit; exact successful Public Product CI run, attempt, workflow,
event and branch; official publisher workflow/ref/commit/run/attempt; actual
selected downloaded CI artifact IDs, names, roles, true attempts, archive
SHA-256 digests and sizes; Node route; all final release asset names, digests
and sizes including the matrix; and the verified local manifest digest/size
(auditing the verified assembly). The published Node route records its exact
tag, commit, release ID and remote asset IDs/digests/sizes checked against the
downloaded packages; it never claims those bytes came from downloaded CI Node
artifacts. The withheld route requires no Node tag, and records the four
actual selected CI Node artifacts. v1 selects exact-attempt names using the
existing selector; it rejects a mismatched or expired input at receipt
creation, never re-labels an older attempt.

## Consumer contract (future HAOS integration)

1. Resolve the exact stable tag and published release, validate the observed
   current-main fence and source/asset identities under the existing policy.
   Download the matrix by immutable release asset ID and compare its bytes,
   size and SHA-256 to GitHub's metadata. A missing or ambiguous release is not
   an approval.
2. Use GitHub CLI to cryptographically verify the **matrix bytes** by digest
   against repository `megamen32/bezhands`, with signer workflow
   `megamen32/bezhands/.github/workflows/publish-full-release.yml`, signer and
   source digest pinned to the exact stable commit, source ref
   `refs/heads/main`, hosted runner required, predicate type above, and JSON
   result. Do not trust unverified JSON or rely on GitHub workflow logs.
3. Validate the verified signing certificate claims, not merely the
   user-controllable predicate: repository URI and numeric ID
   `1235588595`, public visibility, GitHub OIDC issuer, exact signer URI and
   digest, exact source digest/ref, workflow_dispatch trigger, GitHub-hosted
   runner, signed timestamp and the exact `runInvocationURI` (includes both
   publisher run and attempt). Require the actual official publisher run and
   that attempt to be completed successfully for that commit, with its
   required jobs and steps successful. Match the receipt's exact CI run and
   attempt against the release's approved Public CI run and successful exact
   product CI/job metadata. Do not infer either attempt from the current run.
4. Require the exact schema, version/tag/source/repository and all expected
   selected input roles and names. Validate every selected ID/digest/size and
   true attempt. A present CI metadata row must match the receipt; expired
   intermediate metadata may be unavailable only when the authenticated
   receipt from the successful official publisher proves the exact selected
   input. Check route-specific Node tag/asset metadata or withheld absence;
   reject a receipt for the other route. Check the exact release asset set,
   sizes and digests against the receipt and independently verify the
   existing matrix/checksum/desktop/Node contracts. Use bounded reads, and
   fail closed on missing, conflicting, stale, malformed or wrong-signer
   evidence. If a valid new release's attestation is not yet visible, retry
   the read a bounded number of times later; never dispatch or republish for
   this reason. There is no expired-artifact fallback to text logs.
5. The receipt excludes the receipt file itself from the asset list; the
   signed predicate is durable metadata attached to the existing matrix
   digest, not a new binary or a historical claim. This producer change
   alone does not make old HAOS verifiers accept expired CI metadata.
   Release acceptance still requires the separate consumer implementation
   and an actual successful future publish/verify scenario.

No existing release is retroactively attested. In particular v1279 predates
this receipt; its expired input metadata remains unavailable.
