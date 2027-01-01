# File sharing

Use the Hub's `file_share` tool to issue resumable HTTPS bearer links for an enrolled Node. Look up the exact schema with `schema({target:'hub',tool:'file_share'})` and the examples in the deployment catalog's `files` intent. A caller needs `file_share` and the corresponding `file_transfer` permission on the target and path. The owner checks the executor's roots or the caller profile's configured roots.

- Push a local file using `file_share({action:'upload_url',target:'file:node-44',path:'/srv/files/report.bin'})`. Run the returned `next_step` from the directory containing the local file. It uses `curl --upload-file ./report.bin URL`.
- Pull a file using `file_share({action:'download_url',target:'file:node-100',path:'/srv/files/report.bin'})`. Run the returned `next_step`. It uses `curl -fL -C - -o ./report.bin URL`.
- For an interrupted upload, run `curl -I URL`, read `Upload-Offset`, then add `-C OFFSET` to the upload command. Retain the original local file until the returned SHA-256 matches it. The executor writes to a staging file in the destination directory and publishes the file atomically when all bytes arrive. Set `overwrite:true` to allow replacement.
- Use `file_share({action:'list'})` to find your grants and `file_share({action:'revoke',id:ID})` to withdraw a link. Upload and download URLs default to 3600 seconds. The `create` alias defaults to 86400 seconds.

Set an HTTPS `HUB_PUBLIC_URL` or `PUBLIC_ORIGIN` on each Node issuing links. Configure its ingress to pass PUT, GET and HEAD for `/_file-share/`, stream requests and responses, and omit capability paths from access logs. A grant's URL carries its bearer secret. Upload resumption requires the owning process and its staging file.

If your container cannot reach the URL, follow the response's `hint`: use `fleet_transfer` between enrolled nodes or run `next_step` on a machine with access to the URL and the local file location. The hub does not probe the caller's network.

Linux CI interrupts both upload and download halfway through a 1 GiB file, checks that curl transfers only the remaining bytes, compares SHA-256 and checks peak RSS growth against 64 MiB per node. To reproduce with isolated processes:

```bash
(cd go-hub && go build -o ../.tmp/e2e-bin/gptadmin-node ./cmd/gptadmin-node)
python3 tests/e2e/node/peer_run.py .tmp/e2e-bin/gptadmin-node --protocol mcp --file-share --share-bytes 1073741824
```

Rollback by restoring the previous Node binary and ingress routing. The previous binary does not serve these bearer URLs. Existing MCP `file_transfer` remains available for bounded private transfers.

## Diagnose `file_transfer` root refusals in 1280

`path is outside configured filesystem ACL roots` is an expected refusal when
the path is outside the roots effective for that caller, target and action.
A successful shell command on the same executor does not establish a grant
for `file_transfer`.

1. In the access review, record the executor identity, the connection's
   effective profile and its revision. Check the profile's `read_roots` for
   `stat` or download and `write_roots` for upload. Include any per-executor
   folders. A filesystem-scoped profile uses those roots instead of the
   executor defaults; with no applicable profile ACL, check the executor's
   effective `SHELLMCP_INSPECT_ROOTS` (see [defaults](READONLY_MODE.md#filesystem-boundary)).
2. Compare the exact request path with the effective roots. Use a clean
   absolute path on the executor: `~` is not expanded, configured roots must
   be existing canonical directories, and symlink components are refused.
3. For approval, identify only the canonical working directory needed, the
   intended connection and executor, and whether read, write or both are
   needed. Request a scoped change only if a required root is absent. Do not
   add a broad temporary or home root just to make a probe pass. If the
   canonical path is already covered for the action, record the build source,
   effective profile revision and exact error for investigation before
   proposing any policy change.

## Copy between nodes

Call the Hub tool with both file targets and their absolute paths.

```javascript
fleet_transfer({
  source: "file:node-100",
  source_path: "/srv/files/report.bin",
  destination: "file:node-44",
  destination_path: "/srv/files/report.bin"
})
```

Both targets must allow the caller's corresponding `file_transfer` action.
When both advertise `file_stream_version: 1`, the destination pulls from the
source using an authenticated HTTP Range request. The source lease binds the
original caller credential, and the destination publishes only after SHA-256
verification. For a remote destination, its configured public Hub origin or
enrolled writer origin must reach the coordinator's HTTPS ingress.

After `status: interrupted`, repeat the same call with the returned
`resume_id`. The destination resumes from its staged `received` byte count.
The copy leases last 15 minutes. Transfer interruption is resumable while
the destination process retains its staging file. A successful receipt reports
`path: node_stream`, `status: completed`, and `verified: true`.

When either peer lacks stream support, compatible legacy file transfers use
`path: hub_relay` and include the applicable size limit. A stream failure
returns an error or resume receipt along the streaming path.

Add `--share-copy` to the local acceptance command to include a copy that
disconnects the source stream near its midpoint and verifies the resumed
destination.
