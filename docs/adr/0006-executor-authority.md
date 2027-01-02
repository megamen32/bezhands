# The addressed executor owns authority

**Status:** Accepted for release/1281. Supersedes [ADR 0001](0001-production-authority.md); it does not change installed 1280 nodes.

A command, its durable result and the authorization or revocation permitting
it belong to the named executor. Each executor maintains its own permissions.
A relay forwards TLS to that name and has no credential, authorization store,
election or write decision. A client verifies the executor identity separately
from the chosen relay. An accepted revocation is a durable update on the
target, not acknowledgement by the relay; an unreachable target cannot
acknowledge it. Revocation does not undo a command already admitted.

The public address is transport, not a shared writer. The operator owns its
route table. A route or machine-list entry grants no command rights and does not
elect a leader. Ordinary OAuth application rights and delegation remain
separate and require explicit consent on the target.

[Cutover and rollback](../EXECUTOR_AUTHORITY_PLAN.md) replace nodes one at a
time, fence old admission before publishing new routes, and never turn a stale
shared snapshot into local rights. 1280 can remain beside the new executors as
long as its old admission cannot reach a converted target. It is not a second
authority for that target.
