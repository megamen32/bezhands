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
- Every voting Hub must answer and run 1.2.8.0 or newer. One that does not know floating servers could lead tomorrow, and the server would be gone.

## What is stored where

| What | Where |
| --- | --- |
| Name, address, owner, allowed tools, sealed headers, former addresses | The shared record store, namespace `floating_mcp`; written only by a change or a move |
| Whether the server answers, its tools, open sessions | Memory of the Hub that saw it |
| Which calls were already asked for | Memory of every voting Hub |

Headers are sealed with a key derived from `OAUTH_CLIENT_SECRET`, together with the name and the address: a changed record cannot send them elsewhere. To change that secret, give the Hubs the new one in turn and leave the old one in `OAUTH_CLIENT_SECRET_PREVIOUS`. Once every voting Hub has the new secret, the leading Hub seals the headers again within a minute; after that the old one can go. Machines that only run commands get neither the headers nor the secret.

## One call, one execution

Only the leading Hub accepts calls. Before it sends a call that may change something, it asks the voting Hubs to keep the call's key for this attempt. A Hub gives a key to the first asker only, so two attempts can never both hold a majority, not even while a former leader is still alive.

- **The key is new:** the leading Hub sends the call itself. If the call certainly did not leave, because no connection was made, another voting Hub tries.
- **The key is known:** the answer is the first result, if a Hub that ran the call still has it, or `task_outcome_unknown`. The call is never sent again.
- **Too few Hubs answered:** the error says `executed:false`, and the call can be repeated with the same key.

A key is remembered for 15 minutes from the end of the call; one call lasts at most 30 minutes. An orderly stop writes the keys to `floating-claims.json`, so an update of all Hubs in a row does not interrupt calls. A Hub that crashed says for 45 minutes that it may have forgotten something. One such Hub of three changes nothing; with two, calls that may change something wait. In a network of one or two Hubs there is no majority, so the leading Hub writes each key to disk before it sends.

Reads, which the server marks with `readOnlyHint`, need no votes.
