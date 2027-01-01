# MCP servers that belong to no machine

An ordinary child MCP is recorded on one machine and stops with it. A **floating** server is an HTTP MCP whose record belongs to the network. Its address is `mcp:net:<name>`, or `/server/net-<name>/mcp` for a client that connects to it alone. It works whichever Hub leads and whichever machine is off.

Use it for a server that every Hub reaches over the network. Keep a server on its machine when it runs there (stdio), listens on `localhost`, or signs in with OAuth: the tokens stay with the machine.

## Manage

Tool `floating_mcp` on `control:hub`, for an administrator or owner:

```js
// new, or replaced as a whole
await mcp.call('control:hub','floating_mcp',{action:'set',name:'phone',title:'Phone',
  url:'https://phone.example/mcp',headers:{Authorization:'Bearer <secret:PHONE_TOKEN>'}})
// from a machine
await mcp.call('control:hub','floating_mcp',{action:'move',name:'phone',from:'mcp:shell:host:Phone'})
await mcp.call('control:hub','floating_mcp',{action:'list'})
await mcp.call('control:hub','floating_mcp',{action:'remove',name:'phone'})
```

- `owner_profile_id` keeps the server personal, exactly as on a machine. `allowed_tools` narrows its tools.
- `move` keeps the owner and the allowed tools. The machine gives its record up only after the server has answered at the new address. Access profiles that name the old address get the new one. The old address, also as a web address, works for 90 more days, and the Hub logs every use of it.
- A machine never shows the headers it keeps, so `move` asks for them again as `<secret:NAME>`.
- No feature switch is needed. Before `set` or `move` can place a server on the network, every voting Hub (including the current leader) must run 1.2.8.0 or newer, answer, and hold the same nonempty `OAUTH_CLIENT_SECRET`. This also applies when the server has no request headers. If readiness cannot be proved, the operation reports why and leaves registrations as they are.

## What is stored where

| What | Where |
| --- | --- |
| Name, address, owner, allowed tools, sealed headers, former addresses | The shared record store, namespace `floating_mcp`; written only by a change or a move |
| Whether the server answers, its tools, open sessions | Memory of the Hub that saw it |
| Which calls were already asked for | Memory of every voting Hub |

Headers are sealed with a key derived from `OAUTH_CLIENT_SECRET`, together with the name and the address: a changed record cannot send them elsewhere. To change that secret, give the Hubs the new one in turn and leave the old one in `OAUTH_CLIENT_SECRET_PREVIOUS`. Existing registrations keep working during the rotation; new placements wait. Once every voting Hub has the new secret, the leading Hub seals the headers again within a minute; after that the old one can go. Machines that only run commands get neither the headers nor the secret.

## One call, one execution

Only the leading Hub accepts calls. What it does before it sends one that may change something depends on the key of the call:

- **No key from the client, the usual case.** The Hub makes a key itself. Nobody can have used it before, so the call goes out at once. The other Hubs hear of the key meanwhile, in case the client uses it again after the leader has changed.
- **A key or an operation number from the client.** The leading Hub asks the voting Hubs to keep the key for this attempt. A Hub gives a key to the first asker only, so two attempts can never both hold a majority, not even while a former leader is still alive.

Then:

- **The key is new:** the leading Hub sends the call itself. If the call certainly did not leave, because no connection was made, another voting Hub tries.
- **The key is known:** the answer is the first result, if a Hub that ran the call still has it, or `task_outcome_unknown`. The call is never sent again.
- **Too few Hubs answered:** the error says `executed:false`, and the call can be repeated with the same key.

A key is remembered for 15 minutes from the end of the call; one call lasts at most 30 minutes. An orderly stop writes the keys to `floating-claims.json`, so an update of all Hubs in a row does not interrupt calls. In a network of one or two Hubs there is no majority, so the leading Hub also writes a client's key to disk before it sends the call.

Reads, which the server marks with `readOnlyHint`, need no votes.

### After a crash

After a power cut a Hub may have forgotten keys, and it says so for 45 minutes. One such Hub of three changes nothing. When most have crashed:

| Call | What happens |
| --- | --- |
| Without a key | Goes out at once |
| With a UUIDv7 key or operation number issued more than 30 seconds after the Hubs started | Goes out at once: the key carries its time |
| With any other key | Not sent. The answer is `task_outcome_unknown`, because the call may have run before the crash. To run it anyway, call without a key |

Two cases remain in which a repeat is taken for a new call: the client repeats a call without a key after a power cut that also lost the note about its lost answer, or it takes over a key made by a Hub that crashed before any other Hub heard of the key.

`tests/e2e/node/floating_mesh.py` runs three Hubs with real mesh daemons and counts what the server executed while the Hubs are killed, frozen and restarted.
