# BezHands admin panel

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

## Panel language

The admin panel and its server-rendered sign-in screen share
`go-hub/internal/hub/panelcopy/{en,ru}.json`. Add both translations and use a
typed key with `t("section.message", { name: value })`. Translate whole phrases
so each language can put the arguments in its own order. Leave names supplied
by people, URLs, protocol names and server diagnostics as data.

By default the panel uses the first supported browser language. The language
picker remembers an explicit choice in a non-authentication cookie scoped to
`/admin`. Missing Russian copy falls back to English; CI rejects missing
translations before release.

From the repository root, `node admin-ui/check-i18n.mjs` checks dictionary
coverage, matching interpolation fields and the entire panel source for
inline UI copy. The Admin panel language workflow also walks every panel
route in Chromium in both languages against an isolated BezHands node.
