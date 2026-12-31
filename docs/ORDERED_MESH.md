# Ordered mesh (T11)

`GPTADMIN_MESH_MODE=ordered` is the default for new installs and upgrades. The Raft mode is gone: a node whose environment still says `GPTADMIN_MESH_MODE=raft` refuses to start and names the way out. Go back to 1.2.7.8, start it once with `GPTADMIN_MESH_MODE=ordered` so that it moves its state, then update. Each Hub persists its replica in `GPTADMIN_CONFIG_DIR/ordered-control.json`.

Run mesh-core's `mesh-node` with a domain public key and signed roster listing the nodes as candidates. Use the ordered coordinator role and the mesh defaults (2-second probes, 3 consecutive misses, 10-second return delay). Supply its local atomic status file to GPTAdmin. The observer's coordinator serves control writes. If the file is unavailable or has no coordinator, the local write check allows the write. An observed failure can leave each partition with its own writer.

Set `GPTADMIN_ORDERED_CONFIG_FILE` or supply `ordered.json` under the config directory. The file contains the local mesh public NodeId in `node_id`, the mesh observer path in `status_file`, the existing private HTTPS identity paths (`tls_cert_file`, `tls_key_file`, `tls_ca_file`), and a `peers` array. Each peer supplies its mesh NodeId in `id`, TLS name in `server_name` and private HTTPS origin in `internal_hub_url`. Include the local node. The [record exchange](#record-exchange) carries a changed record to reachable enrolled peers. Records compare by HLC physical time, logical counter, then origin NodeId. Deletes retain a tombstone. Request reservations carry a TTL and partitions may accept duplicate requests. A fresh standalone install may omit this file and starts with a local ordered store. The optional `GPTADMIN_MESH_CORE_SOCKET` service remains disabled when unset.

## First-start migration

On the first ordered start, GPTAdmin imports missing keys from the node's own state files. The sequence is access profiles, tool lists per connection, enrollment registry, membership nodes and grants, `exposures.json` grants plus HMAC/base-domain metadata, and the persisted idempotency reservations with their remaining TTL. Each import receives a fresh HLC record only when that namespace/key is absent, so restarting the process or rerunning the upgrade is safe. A node without a readable local projection starts with an empty replica and learns records through the existing ordered peer digest exchange.

| Record | Where it lives |
| --- | --- |
| Executor enrollment | LWW enrollment per executor. |
| Access policy | Access profiles replicate per profile ID. |
| Tool list per connection | LWW record per connection. Every Hub that can answer `tools/list` offers the same tools. |
| Service routes | One record per exposure plus shared exposure settings. |
| Authority | mesh-node publishes the local coordinator view. |
| Request keys | Local reservations use the existing operation transitions with TTL and stay on their Hub. The executor's journal decides a retry. |
| Membership | GPTAdmin member and join-grant records replicate by key. The signed roster determines the coordinator candidates. |

## Public ingress (opt-in)

Use one nginx admission point, not one writer-only LAN port per Node. Both
ports could accept writes during a partition. The operator signs the candidate
roster; each meshd selects its own coordinator by ascending priority then NodeId,
after missed probes and the recovery delay. nginx neither elects nor promotes.
The delay is not an exclusive lease. `/healthz`, a successful TCP dial, a missing
peer, and the generic local readiness check do not confer authority.

The existing loopback `/_gptadmin/ingress-readyz?role=coordinator` asks every
other signed roster member. All upgraded Nodes must have live meshd, fresh
matching status mirrors, initialized auth snapshots, the same coordinator and
exactly one writable owner. A returning owner behind the other generation is
denied. A successful decision returns 204 and `X-GPTAdmin-Writer`.
Only the observation crosses `gptadmin-control`; this lookup has
no user credential. The destination independently checks the expected identity
and its own current admission before processing the original request.

**Three-member admission.** The resolver takes no peer. It reads the signed
roster from `meshd /v1/status`, never the transport peer list, and admits a
writer only when two distinct members agree: the writable member naming itself
and one other member naming it as coordinator. The writer may be the local Node
or any other roster member. A silent member is not waited for once the answers
so far already decide, so one down member adds no delay. Disagreement, a writer
behind the local generation or a node outside the roster returns 403.

`tests/e2e/node/ordered_ingress.py` renders `deploy/ordered-ingress/` for nginx.
Use the map once in `http`, the server fragment in each public server and
the location fragment in place of its public `proxy_pass`. `LOCAL_ADDR` must
be a loopback address and port. Render one map line per member from the signed
roster: the local Node to the loopback address, every other member to an
operator-approved private endpoint; never use a returned address. Preserve
TLS, the existing pause guard, private bootstrap logging, Host, forwarded
headers, Upgrade and streaming settings in both public locations. Override
`X-GPTAdmin-Expected-Writer`, disable upstream retry and strip every client
header and body from the internal subrequest.
Keep direct observer, synchronization, enrollment recovery, local health and
physical executor paths independent. Member heartbeats and control connections
using the public writer URL need the same writer decision as MCP and admin.

Disagreement or loss of either observation prevents shared writes. For MCP,
the relay call endpoint and server inventory, nginx can instead select the
local Node in restricted `independent` mode. The Node checks the actual path,
method and bounded body before normal snapshot, credential and profile checks.
This permits MCP discovery, initialization, tool listings, server inventory and
an argument-free `system_resource_summary` on a pinned local shell. Both OAuth
discovery documents are always served this way, without asking a peer: they are
built from configuration alone. Other calls return 503 before execution. A token that requires online verification
does not gain offline privileges. Install both upgraded Nodes before enabling
the snippets. Never route a failed or uncertain upstream request a second time.

A refusal names its cause. The resolver answers 403 with
`X-GPTAdmin-Writer-Reason` and logs `ordered ingress refused reason=… peer=…`;
the destination fence keeps `detail` and adds `reason`. `peer_unanswered` is a
failure to establish an agreed writer, `coordinator_disagreement` and
`coordinator_in_transition` are views that have not converged, such as a member
that still waits before it gives a returning owner its role back, `writer_behind`
and `divergent_authority` are a returning owner behind this reader,
`writer_not_writable` is the routed writer before its own authority is ready.
Log `$gptadmin_writer_reason` beside the request to attribute a 503 window
instead of guessing.

The resolver asks the signed roster, ignoring the legacy fixed `peer` selector.
It retries a failed read of the nominated writer once within the existing witness
deadline, and asks a writer that said nothing again while its budget lasts
(`writer_unanswered`). A conflicting observation is not retried.

A member writes several files when rights change, and a loaded disk can hold
that for seconds. Meanwhile it states the authority being replaced, for routing
only, so neither the coordinator nor the member that owns the entry closes it.
The destination fence still requires the finished commit and waits up to 5
seconds for it before the request runs. A failed commit is neither routed nor
served.

A stopped disk is different: the Hub keeps answering its peers from memory while
every request that needs its state hangs. Each member therefore measures how long
its own state locks have been unavailable. Past 5 seconds a coordinator answers
that it is not writable, so the entry serves the `independent` subset and refuses
the rest at once. Requests that were already inside it wait for the disk, because
their effect is unknown. The entry logs `writer_stalled`, and the coordinator logs
once per stall which lock is held and which of its functions wait for the disk,
then how long it lasted.

Past 10 seconds the Hub asks its MeshD to withdraw the node from the succession
(`POST /v1/withdraw`). Every member learns it from the next probe and the role
goes to the next candidate, which still needs its majority before it writes. The
withdrawal ends 5 minutes after the last sign of a stopped disk, so a series of
pauses moves the role once. Shorter pauses never move it. While any live member
runs a MeshD without this call, the role stays where it is.

A change of rights that takes longer than a second asks the majority again before
it counts. When the role moved meanwhile, the former coordinator puts its previous
authority back and answers with an error. Its late write therefore never competes
with a generation of its successor, and it catches up as an ordinary member.

Half way through its validity one member renews the signed list of members.
Until a member has the new revision it agrees with the renewing one on no writer
(`roster_in_transition`, `invalid_roster`). Every member therefore asks for it
from the moment the renewal is due, each second, and the entry asks again within
its budget instead of refusing. `--scenario renewal` of
`ordered_writer_restart.py` allows no refusal.

The final live coordinator check and nginx route for the agreed writer are both required.
`tests/e2e/node/ordered_writer_restart.py`
measures three members through the production resolver: a Hub restarted within
a second, a stop held past the mirror's freshness, and an isolated mesh where
every member self-elects. Each must recover within 30 seconds and stay recovered.

A planned stop keeps the entrance open. systemd holds the listening socket, so a
connection that the Node no longer accepts waits instead of being refused, and on
the member behind the public address everybody waits with it. The Node therefore
finishes in this order, within `GPTADMIN_SHUTDOWN_GRACE_SECS`: idle polls end at
once; requests in progress get a third of the grace; commands without a worker of
their own get the rest; the listener closes last, for at most five seconds. After a
handoff new connections wait for the successor for one second, then this Node
accepts them again. In the last step a caller that waits for a command gets
`running` with its task ID, and a call from the writer over the node connection
gets a retryable `503` with `executed: false`.

A Node restarts together with its MeshD, which comes back on another UDP port.
The stopping MeshD closes its connections, so the other members ask it anew
instead of waiting for the old connection to expire, and the role does not move.
`--scenario node` measures this and allows 4 seconds. After a crash nobody
says goodbye: `--scenario crash` allows 15 seconds, because the old connection
ends after 10 seconds of silence. `--scenario member` stops another member and
checks that the writer answers at once all the time. All three need a relay binary in
`GPTADMIN_QA_MESH_COMMANDS`. `--member-mesh` gives the two other members the
MeshD of another version.

Run `--scenario fleet` in a fresh network namespace with `socat` installed to
enroll both readers and route the loopback-only successor through a private
forwarder. The original writer stays down until public discovery of the
exposure list completes on the successor. The final check requires the priority
writer to return and both other members to become readers. The interval from
first failure to sustained recovery can include successful calls in between.

No shell mutation is retried by this path. A dropped reply after execution
is not evidence of non-execution. Retriable effects require durable deduplication
at the target with the same operation key across Hubs, recovery of pending
delivery, and bounded expiry of completed receipts. The direct failover test
stops the former process and proves the survivor can serve; the guarded public
path deliberately cannot infer that stop from a timeout. Automatic single-node
availability with partition-wide exclusion requires a separate durable fence
or exclusive lease. This check cannot fence other entry points, revoke already
dispatched work, or turn LWW into consensus. Recover uncertain edits by their
actor-bound receipt, never by nginx retry.

Before activation, reconcile managed and installed upstream inventories, save
the exact active configuration for rollback, and verify both identities, auth
generations, resource headroom and authenticated MCP admission directly. Test
the candidate with nginx config validation and isolated heartbeat, MCP, browser
and lost-agreement checks. Coordinate activation via the managed ingress
controller; retain the admission pause if rollback would select a reader.

### Manual recovery with one of four candidates

`gptadmin-node manual-leader` runs as root on the node itself, beside its
running Hub, when one candidate is all that is left of the mesh. Three of four
voters off means no right can change: every change asks the majority.

The command verifies the installed roster (`roster_file` of the observer
configuration) and signs a new one from it with the domain key, which must lie
beside that file (`domain.key`, or `successor.key` after signer rotation; the
refusal names the path to copy it to). Only the serial (+1000), the issue time
(the validity length stays) and the roles of the other candidates change: they
stay listed as `relay`, without a vote, so they read the new order when they
return and never form a second leader. A relay receives no rights: it keeps
serving reads with the rights it left with. Every other signed field stays as
the domain key holder wrote it. The node adopts the file as any signed update
within seconds and confirms writes alone.

The exact previous file is kept beside the roster as
`roster.json.before-manual-leader` when the command runs; a repeated run
changes nothing.

The way back has two steps, and the owner starts only the first. Once the other
candidates are back, `gptadmin-node manual-leader --restore` signs a transition
order: the saved candidates vote again under this node, which keeps priority 0
while the others follow in their saved order; nodes that joined since keep
their current roles; a revocation signed since outranks the saved order. The
returned nodes now receive the rights changed here, and this node changes no
right until a majority of candidates is on the line again. The node itself
signs the saved order under the next serial as soon as a majority of the
candidates holds the rights of this node, writes `manual leader: прежний
порядок возвращён` to its log and removes the saved file. The rights changed
while alone are not undone: the old leader finds them at the majority. Keep the
domain key on this node until that line appears; a repeated `--restore`
meanwhile changes nothing.

The command refuses a roster that is not `mesh-roster/2`, a node that is not a
candidate or is already the only one, a restore with nothing saved or while the
way back is under way, a saved order from another domain, a clock behind the
roster's issue time, a roster file that changed while the command ran and a
missing key. It also refuses while the observer sees another
candidate alive, waits up to 30 s for a judgement of the ones it does not know
yet and refuses when the observer has been silent for over 60 s. `--restore`
only warns about the candidates that are still away.

A node that starts or restarts does not lead until its first roster pull round
asked every other member of its roster once (`roster_settle`); a member that
follows another node's lead is not held back. Three candidates that return
together therefore read the new order before any of them can write on the old
one. Three that cannot reach the fourth are still the old majority until the
network heals; the fourth never accepts what they wrote under the old serial.

## Record exchange

One exchange runs per peer, over MeshD when it is configured and over the private
HTTPS origins otherwise. A pair compares fingerprints of the shared records. When
both sides have read each other's current version, they stay silent and compare
again every 30 seconds. A local change starts an exchange at once; an unconfirmed
one is offered again after 2 seconds. Records travel in parts of at most 96 KiB,
because MeshD refuses a control reply over 128 KiB.

Executor enrollments stay shared: the next coordinator knows an executor's own
credential only from its record. Idempotency reservations do not leave their Hub.
A follower saves the executors it hears locally and never tries to order an
enrollment. MeshD's load tables have no reader here, so generated configs publish
them once an hour.

The Hub keeps the last observer view in memory. `status_file` still carries it to
other processes, but a blocked disk no longer makes this Hub refuse admission.

`sudo unshare -n python3 tests/e2e/node/ordered_sync_traffic.py NODE MESH_BIN_DIR`
counts the traffic of three idle members and times one change. Add
`--old-node NODE --old-member a` to check a domain with two releases.
`ordered_slow_commit.py` beside it, run the same way, slows one member's disk while
rights change and fails on any refusal at the public entry. With `--freeze 40` the
coordinator's disk stops instead, and it fails on any request that hangs.

## A coordinator that comes back

The role returns by priority, but another node may have changed rights
meanwhile. A Node that has just started, or has lost the role, therefore acts as
a reader. It asks the other voters what they hold. If one holds a newer
generation, the Node takes that voter's rights directly over the signed mesh, in
parts of 512 KiB, and checks them against the digest the voter stated. Only then,
and only with the consent of the majority, does it write again. Its log says
`rights are not confirmed yet` with the reason while it waits.

The first change a successor makes skips 1000 generations. The former
coordinator may have made a few that reached only some members, and those would
refuse other rights under the same number.

`tests/e2e/node/ordered_source_change.py` moves the role away from a network's
first coordinator and back. A plain client, running or asleep, must keep its
commands and receive the rights issued by each of them.

## Which address a member uses

A member keeps one address for the coordinator, and that must be the shared one,
which follows the role. The coordinator names it in every heartbeat answer. A
successor names the address it uses as a member itself, not its own.

When a heartbeat fails, the member looks for the coordinator at once. A voter
asks MeshD who leads and goes to the address that node states for itself, even
if the installation ties it to another one with `GPTADMIN_NODE_SEED` and
`GPTADMIN_NODE_WRITER_CONNECT_TO`. A client tries the shared address, its seed
and the candidates of the signed list. Both ask `/healthz` without a key and
switch their queue only after a heartbeat there. A command waits in one queue
only, so it runs once.

A coordinator that never joined the network has a row in the member list under its
executor's id, without a credential. Once the same executor has an enrolled row,
lookups by name skip the first one, and a member that takes the role writes no
such row at all.

A node whose disk stopped takes no role for 5 minutes after it recovers. If the
disk stops again within an hour after that, the wait doubles, up to an hour.

`ordered_source_change.py --own-addresses` checks this with a tied voter, a
plain client and both servers that led; `--stall 3` stops the first coordinator's disk three times instead
of its programs, and the role may move once.

## A client that is refused

A client that has not taken the network's current rights for ten minutes, or has
been denied its command queue for as long, carries `problem` with the reason in
`discover`. A client that is simply switched off does not.

## Commands while the writer is unavailable

A reader can verify a managed durable bearer against the last token record it
applied when the operator sets `GPTADMIN_OFFLINE_DURABLE_BEARER=1` on that node.
It is off by default. The check uses the stored credential digest and the
existing expiry, revocation, audience, profile and tool policy, and needs no
signing key of the issuer.

With a bound full-access profile whose approval mode is unrestricted, a caller
can start an addressed `shell_exec` through `mcp.tasks.start` on a reachable
node. That node forwards it over its configured HTTPS peer route, and the
receiving node checks the caller's grant and its local executor identity again.
A profile that needs approval cannot start a task this way. When the reply to a
write is lost, the answer says that the outcome is unknown and nothing is sent a
second time. The returned task ID names the executor's owner; the same caller
reads the result there or through the ingress. Rights changed elsewhere during
the outage apply after the next synchronization.

Admission failures keep their error text and add a stable `code`, `reason_code`,
`stage`, `retryable` and `executed:false`: 503 for unavailable readiness, 429 for
capacity, 504 for a timeout, 502 for upstream transport or an invalid proof, and
409 for a control-source or snapshot-generation conflict. A rejected credential
still gets the ordinary authorization challenge.

## Development acceptance

Run `sudo unshare -n python3 tests/e2e/node/ordered_mesh.py /absolute/path/to/gptadmin-node /absolute/path/to/mesh-bin` on Linux with nginx, iproute2, util-linux, OpenSSL, mesh-node and mesh-roster available. The scenario uses private test credentials, a signed roster, a temporary bridge and a separate network namespace for each of two nodes. A TLS ingress must continue serving the same route through primary failure and return.

Add `--member-recovery` to exercise the packaged meshd and an owner-enrolled reader. Its native heartbeat must bootstrap the snapshot without an external synchronization script. The same caller executes a real command before the outage, on the alternate coordinator, and after the primary returns. The test requires reader authority to recover without a reader restart or a newer auth generation, then initializes MCP directly on that reader. Explicit pre-execution retryable rejections may be retried; accepted or unknown deliveries are never replayed. Public Product CI runs this gate against the exact Linux amd64 release package.

T13 covers migration of existing authority data, the full authorization and enrollment lifecycle under partitions, operational rollback, and long-running retention and load.


## First-run observer provisioning

The node package may carry `mesh-node` and `mesh-roster` beside
`gptadmin-node`. When ordered mode starts without `ordered.json`, it creates
`ordered-mesh/node.key`, a domain signing key, a signed single-node roster,
the pinned `domain.key.pub`, `observer.json`, and `ordered.json`, then
supervises `mesh-node` until the Hub stops. `GPTADMIN_ORDERED_INVITATION`
points to an invitation produced by `mesh-roster publish` on an existing
domain. `GPTADMIN_ORDERED_PEERS_JSON` supplies the private Hub peer entries
needed for digest exchange. If the tools or invitation cannot be read, the
Hub continues with its local ordered store and serves requests.

### One observer per node

One iroh endpoint owns `node.key`. When `ordered.json` names a `mesh_socket`,
the Hub supervises `meshd` alone: the daemon runs the succession rounds and
serves its view over the socket, and the Hub republishes that view into
`status_file` for file consumers. Only a node without the daemon runs
`mesh-node`. Starting both with one key leaves them competing for the relay
binding, and one of the two views sees every peer dead.

A status file older than one minute is a leftover, not an observation: the
node no longer runs an observer, so the recorded coordinator does not fence
its writes. `/healthz` reports the inputs under `ordered`: `observer`,
`coordinator`, `roster_member`, `status_fresh` and `writable`. `node_id` and
`writer_id` are mesh NodeIds, so the coordinator's own id equals the writer id
every other node reports.

Every member must hold the same signed roster, and the roster must list each
node's mesh NodeId. Distribution is manual: publish on the domain key holder
and copy the signed file to each node's `roster_file`; a strictly greater
version replaces the cached one. A node missing from the roster never becomes
the coordinator and keeps refusing control writes.

### Replicated profiles and local instruction sets

The `policy` records reach every node, but each node provisions its own named
instruction sets. A profile bound to a set this node does not have stays
loaded with its restrictions; only its instruction context fails closed, and
`/healthz` names the profile under `access_profiles_dangling`. Provision the
missing set on that node to clear the entry.

## OAuth consent through the reader

`oauth_writer_return.py NODE MESH_BIN_DIR --third-writer` uses one browser consent,
then refreshes on A, C, B and A again through the same TLS address. With A offline,
the fixture signs a new priority order to keep C available as B's witness.

A refresh token is an ordinary control record. The coordinator saves it under the
same majority check as any access change and asks its peers nothing about the token.
The access snapshot goes only from the enrolled writer to its readers, so the last
refresh of each connection is also a shared record (`oauth_refresh`): token ID,
digest, issue and expiry time, never the bearer. A Hub that takes the role follows
that record from an existing active grant, inheriting its local scope and
connection. A connection revoked there stays revoked, and a missing registration
is not bootstrapped. If the coordinator dies before the record reaches a peer,
usually well under two seconds, that one application signs in again.

The public Node artifact gate runs `ordered_mesh.py --member-recovery --ws-recovery --client-access`.
The browser enters through TLS and reader-side nginx. The consent request, code exchange,
refresh and effective access probes must reach the agreed writer. A missing registration
is an error even when the callback is globally allowed. The writer imports the old root
registration file only at generation zero; later restarts load the active snapshot.
The owner can restore an absent record with a same-origin authenticated POST to
`/admin/api/oauth/recover-registration` containing `client_id` and `redirect_uri`.
The original local registration must exist, be active and contain the exact callback.
Recovery never chooses a grant. Start authorization again after recovery.

The first refresh record ID is the signed `connection_id` across rotations. The separate
`oauth_binding_id` selects an explicit permission row in the admin inventory. Old grants
keep their original registration policy and cannot be selected for replacement by alias,
callback or issue time. A bearer without verified lineage must refresh or reauthorize
before keyed executor retries. A new authorization does not revoke old siblings.
