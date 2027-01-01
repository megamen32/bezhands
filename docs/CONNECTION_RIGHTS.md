# Signed connection rights

The leading node signs one decision per connection. Other nodes and executors
check that decision themselves, so an ordinary command needs no request to the
leader. This page covers ordinary queued commands. Client-signed original
commands (`original_command_v1`) keep their own signed rights.

## How a command is admitted

1. The leader signs a record for every live connection: a digest of the
   connection identity, the machines it may use, a version and an end time.
   The signing key is derived from `OAUTH_CLIENT_SECRET`, which every node that
   can lead already has. No new secret is created.
   A server that can lead names the `key_id` it would sign with when it fetches
   the set. If the id differs from the coordinator's, the machine list and
   `discover` say so after ten minutes, and the coordinator's log at once. Such
   a server would refuse every current sign-in as soon as it leads.
2. Every enrolled node fetches the signed set after its heartbeat, normally
   every 30 seconds, and saves it in `connection_rights.json` (mode `0600`).
   The set contains digests and no credentials.
3. New OAuth access tokens carry the issuer's signature in the token header. A
   node checks the token, the client registration and the signed decision
   locally. It asks the leader only when it cannot decide: a token issued before
   the update, a connection it has not heard of, an expired decision, or an
   access state older than the decisions.
4. The Hub puts the caller's decision into the queue offer. The executor verifies
   it immediately before it records the start of the command.

The Hub still decides which tool, folder and action are allowed. The executor
checks that the connection is live, not expired and allowed on this machine.
It relies on its Hub to name the calling connection correctly.

## How long revoked access can still work

| Situation | Longest delay |
|---|---|
| Node and executor are connected | about one minute: one heartbeat, then the next poll |
| Node is cut off from the leader, OAuth client (ChatGPT, Claude) | `revoked_access_max_hours`, but never longer than the access token, 12 hours |
| Node is cut off from the leader, permanent token, executor that checks | `revoked_access_max_hours`, 24 hours by default |
| Node is cut off from the leader, permanent token, executor that does not check | until the connection to a leader returns, as before |

Home revokes access immediately. The leader asks each signed `standby` over
the mesh to fetch decisions and profile restrictions without credentials.
The next `known` after saving the set confirms delivery. A new leader starts
with delivery unknown. If all of home disappears in the seconds between
revocation and confirmation, machines outside home that missed the revocation
can still accept access through the standby until the signature expires
(`revoked_access_max_hours` from the last renewal, at most seven days for
standby grants) or the owner switches off the standby.

A command that has already started is not stopped. When no node can lead for the
whole lifetime, decisions expire and commands are refused until a leader returns.

## Using a standby outside home

Choose a machine outside the home network and add it to the signed node roster
with the `standby` role: install it with a join grant from home and
`--ordered-role standby` (the writer must be 1279 or later). It must not also be an entry, hold
`OAUTH_CLIENT_SECRET`, or run on an address used by the entry. The `SHELL_TOKEN`
that its install generated opens nothing on it; never copy one from home.
Its node key opens only the signed rights at home, so agents do not see the
standby itself as a machine; to run commands on it, install a separate client there. The entry tries
all candidates first and the standby only after them. Every client that may use
the standby must verify signed connection rights on its executor; otherwise the
standby refuses to send it commands. After adding or changing the roster, wait
one full signed-rights signature lifetime before relying on the standby, so all candidates
and the standby have observed the signed change.

While all home candidates are unavailable, the standby can accept existing
connections and queue ordinary commands only to outside machines that check
signed rights. It cannot issue or renew access, revoke access, handle secrets,
or command home machines. Access and queued commands stop when the signed
connection rights expire. Commands already started are not stopped. To disable
the standby, remove its role from the signed roster; it stops being selected
after the roster update reaches the entry. This does not replace revocation:
if home disappears before a revocation reaches the standby, the old grant can
remain usable until its signed expiry (up to seven days). The standby keeps
the first and last sign-in of each connection in `standby-access.json` and
hands them to the leader when home is back. They then appear in the admin
Journal's security-only filter as «Вход через запасной узел» with the client,
the times and the standby. Replace only those client tokens; BezHands does not
revoke or replace them automatically.

Home sends `token_profiles` with the profiles: each token ID refers to a
profile ID and carries the token's scope and access mode. The standby refuses
a missing binding or unknown profile. It applies the same tool, folder and
job ownership checks as home. A connection home does not narrow, such as the
owner's own chat, is bound to `owner-superuser` while that profile has no
limits; otherwise it has no access on the standby. Reading every file as root
(`inspect_all_files`) works only at home.

OAuth applications are listed in the same bundle without their refresh token or
its digest. The standby accepts the token by the commitment in the signed
decision and answers `/oauth/token` with its own access token for at most an
hour. It does not rotate or return the refresh token, so the application keeps
the one that home accepts.

The standby approves no machine itself. With the signed decisions, home sends
it `approved_machines`: the machines the owner approved that report a device
key, signed with the key of the decisions. Each entry is
`{"shell_token_hash", "name", "server_id", "public_key", "fingerprint"}`,
sorted by name. `shell_token_hash` is the hex SHA-256 of the machine's own
credential, or of the shared credential for machines without an individual
binding. A missing hash disables login. The executor reports the remaining
fields in every poll; `fingerprint` is `SHA256:` and the
unpadded base64url SHA-256 of the raw `public_key`. The ed25519 signature covers
`bezhands/approved-machines/v1\n` followed by the JSON of the `machines` array
(Go `connectionrights.SignMachines` and `VerifyMachines`). A machine polling the
standby is approved only when its name, device ID and key all match an entry:
the shared shell token and a name alone prove nothing. A machine approved at
home without a device key (an executor older than the key) cannot use the
standby; a machine approved after the last delivery waits for the next one.
The executor does not yet prove that it holds the key on each poll.

Checked end to end in `tests/e2e/node/home_loss.py` (GitHub only): all three
candidates go away, the standby runs an allowed command on an outside machine,
refuses a revoked connection, home machines and any new access; home returns
under load, the entry routes home again, no command runs twice and the
Journal lists only the connection that used the standby.

A revocation has to reach one more node before the leader is lost. If the leader
dies within that heartbeat, the next leader does not know of it, and access stays
until the former leader returns or the connection is revoked again.

An executor remembers a revocation across restarts. An older grant from a Hub
that missed the revocation does not restore access.

A crash or a full disk while an executor saves a decision does not lock it. It
continues from the last complete file. If the file itself is damaged, it starts
empty and logs `saved access decisions are damaged`; the Hub sends current
decisions with the next commands.

## Settings

| Setting | Where | Default | Purpose |
|---|---|---|---|
| `revoked_access_max_hours` | Hub settings, on every Hub that can lead | `24` | Longest time a cut off node can accept a connection revoked meanwhile, 1 to 720 hours. Decisions are signed for this long and renewed about hourly, sooner for short values. No restart is needed. |
| `SHELLMCP_CONNECTION_RIGHTS_KEY` | separate executor | empty | Empty disables enrollment and local checks. `home` learns and checks the home key. An explicit public key pins it directly. An unusable value refuses queued commands. |
| `OAUTH_CLIENT_SECRET_PREVIOUS` | each Hub that can lead | empty | Previous OAuth secret, used once per rotation to sign the new public key. |

A shorter time takes effect as earlier decisions run out. It also shortens the
time that allowed commands keep working when no node can lead.

`GET /healthz` returns `connection_rights` with the public `key`, its short
`key_id`, the number of records and whether this node signs them.

## Which executors check

**The executor of a node** needs no setting. It runs in one process with its Hub
and takes the key that this Hub accepted from its enrolled leader. The check
starts with the first signed set and stays on across restarts. Until then, for
example beside a leader older than 1277 or without `OAUTH_CLIENT_SECRET`, the Hub
asks the leader as before. The log says
`signed connection rights required for queued commands key_id=…`. On Windows a
node's executor does not check, because its files have no owner-only mode.

**A separate executor** with an empty setting sends no `home_key`, stores no
key and relies on the Hub, including on a spare. To check decisions locally,
set `SHELLMCP_CONNECTION_RIGHTS_KEY=home` on a non-Windows executor with an
identity directory and verified HTTPS. Enroll while the home node leads.
The first poll with signed decisions saves `connection-home.pub` only if absent.
An unreadable or damaged file stops queue polling. The executor reports the
failure by heartbeat so `discover` shows `problem` even on a queue-only client.
Older Hubs cannot enroll a
client. Check `executor_checks_signed_rights` in `discover` with `detail=full`
before switching to a spare; the brief card shows only the caller's own
`commands_allowed`, never the executor's check.

When changing `OAUTH_CLIENT_SECRET`, set `OAUTH_CLIENT_SECRET_PREVIOUS` to the
old value on every potential leader. Each can sign the new public key. Only
the last eight public transitions travel in `connection_rights.json`. Keep the
old secret until all opted-in clients have switched, then remove the setting.
If omitted, add it later and restart the Hub; clients retry automatically.
Without a verified path `discover` shows `problem` and commands fail with
`executed:false`.

If the old secret is lost and no path remains, use another way into the machine
such as SSH. Verify `connection_rights.key` on the trusted home `/healthz` and
run `shellmcp-go set-home-key PUBLIC_KEY` as the service user with the same
identity directory. The next poll reads the repaired file.

## A node that cannot sign

A node outside home can hold every signed decision without the signing key and
serve commands while no node at home answers. It must not be able to act for a
connection that never came to it. This starts when the signed list of members
names a node with the role `standby`. Until then nothing below applies.

- Each decision then also names up to four commitments: hashes of the digests of
  the connection's live credentials, a permanent token or refresh tokens. Access
  tokens are not among them.
- A node that can lead signs every offer for one machine and one job
  (`connection_offer`). It never sends a digest.
- A node that cannot sign shows the digest itself (`connection_proof`). It learns
  a digest only when a client presents the credential.
- The executor needs one of the two. Work that a Hub starts itself is bound to a
  value derived from `OAUTH_CLIENT_SECRET`, so only home can deliver it.

What a taken over standby still can do: anything on the allowed machines in the
name of a connection that came through it, beyond the tools and folders of its
profile, because the Hub checks those. It cannot use other connections, extend a
decision or add rights.

Before such a node is listed:

- every executor it serves must run this version and check decisions;
- decisions issued earlier carry no commitment. A machine that has not seen a
  newer one accepts them until they end, so wait one `revoked_access_max_hours`
  after listing before relying on this;
- the node must not receive or keep the access state with digests, and must not
  have `OAUTH_CLIENT_SECRET`.

A profile can then name 60 machines instead of 64.

## Changing OAUTH_CLIENT_SECRET

The signing key is derived from this secret, so it changes too. Nodes follow by
themselves: replace the secret on one node after the other and restart each.
Permanent tokens keep working. OAuth clients sign in again, because their tokens
were signed with the former secret.

- A node with the former secret takes the new key from its leader's next set.
- An executor accepts the replaced key for two more minutes, for commands that
  were already queued. A decision that refuses this machine, known under
  either key, applies to both.
- A set with another key and an older access state is ignored, so a leader that
  was cut off with the former secret cannot bring old access back.
- A separate executor with a pinned key needs the new value at the same moment.

## Refusals

Every refusal says `executed: false`.

| Code | Meaning |
|---|---|
| `access_revoked` | The connection was revoked. |
| `access_rights_expired` | No leader has renewed the decision in time. |
| `access_machine_denied` | The connection has no access to this machine. |
| `access_rights_missing` | The Hub sent no decision, usually because it is older. |
| `access_rights_invalid` | The decision does not match the trusted key. |
| `access_proof_missing` | The node that delivered the command neither can lead nor proved that the connection came to it. |
| `access_rights_unavailable` | The executor cannot read or save decisions, or its key is unusable. |

## Limits

- A profile can name up to 64 machines. With more, connections of that profile
  reach no machine through an executor that checks decisions, and the leader
  logs the reason. Allow every machine or split the profile.
- A target that does not name a machine, such as a virtual MCP, does not narrow
  the machine list. The Hub still checks that target.
- A heartbeat reply names the 32 newest revocations. Others arrive with the
  commands they concern. They never travel with other commands, so revoking many
  connections at once does not shrink the room for a command. A Hub of 1277
  sends them with every command: an executor that accepts 16 KB per command
  then refuses all but short ones until the revocations end.
- An executor remembers up to 128 connections with unexpired decisions. When
  the memory is full, a new connection takes the place of the grant that ends
  first. A decision that refuses this machine keeps its place.
  Announced revocations of connections that never worked on this machine take
  at most half of that room. Such a connection still brings its own newest
  decision with its first command.
- Direct `POST /exec` calls do not use the queue and keep their own admission.
- The executor check needs a system with POSIX file permissions. A separate
  executor on Windows must not set the key.
- Saved secrets are a separate matter. A node uses its own secret store first
  and asks the leader for the rest, so while the leader is down a command whose
  secret is saved only on the leader fails with "secret not found".
- While the network is split, two nodes can lead at once. Each side then follows
  the decisions of its own leader until the network is whole.

## Check on a two-node stand

`ordered_mesh.py --member-recovery --ws-recovery --connection-rights` starts two
real nodes, replaces `OAUTH_CLIENT_SECRET` on both under a stream of commands,
revokes two connections and kills the leader. Add `--upgrade-from OLD_NODE` to start from an older version. The other
requirements are the same as in [Expose service](./EXPOSE_SERVICE.md).
