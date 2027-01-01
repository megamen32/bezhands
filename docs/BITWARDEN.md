# Bitwarden sync

The hub reads the logins of one shared collection in a Bitwarden account and
makes them saved secrets that agents use by name, as `<secret:NAME>`. A new
password that an agent promotes goes back to Bitwarden. Nothing else leaves.

## Setting

`GPTADMIN_BITWARDEN_SECRET` holds the reference of a saved hub secret. Its value
is JSON: `{"email":"…","password":"…","client_id":"…","client_secret":"…"}`.
Empty (the default) means no sync. Only the writer node talks to Bitwarden.

## Setup

1. Create a second, free Bitwarden account for the agents.
2. In your account, create an organisation and a collection (for example
   "Для агентов"), invite the agents account with read and write access, and put
   the logins agents may use into it.
3. In the agents account, create an API key (Settings, Security, Keys) and copy
   `client_id` and `client_secret`.
4. Save the JSON above as a hub secret through the secret input page. Remember it
   under a name such as `bitwarden-agents-sync`, copy its `secret_ref` into
   `GPTADMIN_BITWARDEN_SECRET`, and restart the hub.

## What is copied

| Bitwarden | Hub |
| --- | --- |
| Login in the collection | Shared secret NAME: the cleaned title (Russian is spelled in Latin) |
| Username | Account |
| Host of each web address | Scope (regex and app addresses are skipped) |
| Password | Value |
| Secure note in the folder «Для агентов» | Shared secret NAME, no account and no sites; its text is the value |

Notes are for keys without a login, such as an API key. They are only read:
change a note in Bitwarden, `promote` over it is refused. Notes anywhere else
are never read.

Not copied: personal items, notes outside «Для агентов», cards, empty items,
items in the bin, and items the hub cannot decrypt (those stay as they are).

## Who sees them

Every full connection that sees shared secrets, and the owner's own chats
(claude.ai or ChatGPT signed in with the owner role). Such a chat sees only the
logins of this folder, not the other shared secrets. A secret set chosen for the
connection can still hide them, for example `none`.

## Changes on both sides

| Situation | Result |
| --- | --- |
| Changed in Bitwarden only | Copied to the hub; the previous value stays as NAME.old |
| Promoted in the hub | Written to Bitwarden; the old password goes to its history |
| Changed on both sides, same value | Recorded, nothing else |
| Changed on both sides, different | Nothing is overwritten; `sync_problem` tells the conflict |
| Removed in Bitwarden | Removed in the hub after the second read in a row |
| Read or sign-in fails | Nothing changes; retries wait 2, 4, 8 … up to 60 minutes |

## Logins that an agent makes for the owner

An agent that creates a login the owner will use saves it with one call, and it
appears in the shared folder within a minute:

```
secret_request({name:"Shop-admin", account:"boss", scope:"https://shop.example", owner_login:true, generate:true})
```

Without `generate` the answer has an `input_url`. A password that lies on a
server goes there without being printed:

```
READ_COMMAND | tr -d '\n' | curl -fsS --data-urlencode value@- INPUT_URL
```

A secret saved earlier is sent by the same call with its name. From then on the
login is a synced one: shared with every connection that sees this folder, and
changed from both sides. `secret_status` shows `source: bitwarden` when it is
there, or `sync_problem` with the reason. Nothing existing is overwritten: when
a login with this name but another password exists, the agent is asked for
another name. With several shared folders the one named «Для агентов» is used.

## Not done

- Synced secrets cannot be forgotten or renamed in the hub; delete the item in
  Bitwarden and it disappears here within minutes.
- Other secrets created in the hub are sent to Bitwarden only by promoting over a NAME.
- TOTP codes, cards, passkeys and attachments.

## Limits

- A full read happens when the account revision changes, a local value differs,
  an item went missing, or 5 minutes passed. A failed write is retried every minute.
- While the last round failed, `secret_status` shows `bitwarden_sync` with the error.
- Whoever holds the agents account can change its logins; keep it to the collection.
