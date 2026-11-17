# Suno2API web UI

The admin console for Suno2API: a React 19 SPA (Vite, TanStack Router + Query,
shadcn/ui, Tailwind v4, i18next) embedded in the Go server.

Imported from SubStudio's console (itself based on shadcn-admin, below), with
its proxy and mailbox features removed.

## Origin and license

Vendored from [satnaing/shadcn-admin](https://github.com/satnaing/shadcn-admin)
at commit `e16c87f` (MIT, © Sat Naing; see `LICENSE`). Changes made on import:

- removed Clerk, the demo features (tasks, chats, apps, help center, the
  two-column sign-in) and `@faker-js/faker`
- wired to the FastAPI backend (see below): users/roles/system-settings admin
  pages, sign-in with 2FA, sign-up, email verification, password reset
- added i18n (`zh` default, `en`) and a language switcher
- the build writes into the Go server's embed directory (`../internal/server/webui/dist/`)

Thirteen `src/components/ui/` primitives were modified upstream for RTL
(`scroll-area`, `sonner`, `separator`, `alert-dialog`, `calendar`, `command`,
`dialog`, `dropdown-menu`, `select`, `table`, `sheet`, `sidebar`, `switch`).
Do not overwrite them with `npx shadcn add`.

## Commands

Requires Node (see `.nvmrc`) and pnpm (see `packageManager` in
`package.json`).

```bash
pnpm install
pnpm dev                    # http://localhost:5173, proxies /api/ to :8000
pnpm build                  # tsc -b + vite build → ../internal/server/webui/dist/
pnpm lint && pnpm format:check
pnpm test                   # vitest in headless Chromium
pnpm knip                   # unused files/exports/deps
```

`pnpm test` needs Playwright's Chromium once: `pnpm test:browser:install`
(on Linux `--with-deps` also installs system packages via sudo; use
`pnpm exec playwright install chromium` to skip that). Point the dev proxy
elsewhere with `API_PROXY_TARGET=http://127.0.0.1:8001 pnpm dev`.

## Backend API

- `src/client/` is generated from the backend's protos: `make gen-client`
  from the repo root runs `make api` (protos → `../openapi.yaml`), then
  `pnpm gen:client`, which runs `scripts/openapi.mjs` (adapts gnostic's
  document: short operation and type names, string enums, nullable
  timestamps; see its header) into `openapi.json` and then
  `@hey-api/openapi-ts` (axios client + TanStack Query helpers). Both outputs
  are committed; the client is excluded from lint/format/knip.
- Function names come from the RPC names (`GetMe` → `getMe`,
  `getMeOptions`); list RPCs return wrapper objects (`{ roles }`,
  `{ permissions }`, `{ items, total, page, pageSize }`).
- `details` on an error is a flat string map; lists in it are
  comma-separated (`missing: "user:create,role:read"`).
- Runtime config: `src/lib/api-client.ts` (same origin, `withCredentials`,
  `X-Requested-With` header the backend requires on non-GET requests).
- Session: an HttpOnly cookie. `me` lives in TanStack Query
  (`src/lib/session.ts`: `useMe`, `useCan`, `can`, `requirePermission`). The
  `_authenticated` route guard loads it and redirects to `/sign-in`; routes
  needing a permission redirect to `/403`; a 401 elsewhere is handled once in
  `main.tsx`. Nav items declare `permission` and are filtered for the user.
- Errors: `src/lib/api-error.ts` maps backend `code`s to translated messages.

## i18n

Keys are the English source strings; translations live in one file per
language, `src/i18n/locales/{en,zh}.json`. Write `t('Some text')`
(components: `useTranslation()`; outside React: `i18n.t` from
`@/i18n/config`; static data: `msg('Some text')`, translated where rendered),
then run `pnpm i18n:sync`: it adds new keys to both languages, lists what
still needs translating in `src/i18n/locales/_reports/`, and moves keys the
code no longer uses to `src/i18n/locales/_extras/` rather than deleting them.
Translate by editing `zh.json` and sync again; commit everything it changes.
`src/i18n/locales.test.ts` fails when the files are out of sync. The full
workflow and the Chinese glossary are in the `i18n` skill
(`../.claude/skills/i18n/SKILL.md`).
