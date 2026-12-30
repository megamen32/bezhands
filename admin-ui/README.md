# GPTAdmin Admin UI

Static React + TypeScript + Vite foundation for the operator console. The
release artifact is the Vite `dist/` directory; Node is only required for
development and CI.

## Local commands

```bash
npm install
npm test
npm run lint
npm run build
```

## Profile instructions contract

The first screen reads and writes `/admin/api/instruction-sets/default` using
same-origin browser credentials:

- `GET` returns `{ "id", "content", "version", "updated_at" }` and an `ETag`
  header.
- `PUT` sends `{ "content": "..." }` with the in-memory `If-Match` ETag.
- `412 Precondition Failed` is rendered as a stale-edit conflict and never
  overwrites the local draft.
- Content is limited to 16 KiB by UTF-8 byte length in the client. The Hub
  remains authoritative and must enforce the same limit node-side.

Authentication is delegated to the existing same-origin admin session. This
UI does not persist credentials or tokens in browser storage.


## Panel languages

The shared English and Russian catalogs live in
[`go-hub/internal/hub/panelcopy/`](../go-hub/internal/hub/panelcopy/).
The Go login page and the React panel share the `bezhands_panel_language`
preference cookie. A saved choice wins over browser languages; unsupported
languages and missing translations fall back to English. User-supplied names,
command output, and upstream diagnostics are data, not translation keys.

Use `t("area.message")` for panel copy and put matching interpolation fields
in both dictionaries. Use `number()` and `formatTimestamp()` for displayed values,
not for wire values or identifiers. Translation keys are typed from English.
The CI copy gate compares remaining inline copy against the base commit:
[`i18n-legacy.txt`](i18n-legacy.txt) lists the only files allowed to carry their
existing literals. Do not add entries. Remove a file when its last literal is
migrated. In CI, a real browser walks the main panel in both languages; the
ConsentScreen component is checked separately without replacing the hub's
existing OAuth transaction.
