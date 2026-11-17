---
name: i18n
description: >-
  Add, change, translate or remove user-facing text in the Suno2API web
  console (webui/src/i18n/locales/{en,zh}.json). Use for any task that writes
  UI copy — t('...'), msg('...'), i18n.t, useTranslation, button / label /
  menu / toast / dialog / placeholder / validation / empty-state text, a
  backend error code shown in the UI — or touches locale files, untranslated
  reports, extras, or translations, even a single key. Load and follow it
  before editing any locale file.
---

# Web console i18n

## How the text is wired

- Two languages: `zh` (default) and `en`. Keys are the English source text.
- One file per language: `webui/src/i18n/locales/{en,zh}.json`, shaped
  `{"translation": {"<English key>": "<text>"}}`. `en.json` is the base.
- In components: `const { t } = useTranslation()` in each component that shows
  text (not passed down from a parent), then `t('Key')`.
- In static data (nav items, option lists, label maps): wrap the literal in
  `msg('Key')` from `@/i18n/msg` and translate where it renders, `t(item.title)`.
- Outside React, e.g. zod messages: resolve lazily so the text follows a
  language switch — `{ error: () => i18n.t('Key') }` with `i18n` from
  `@/i18n/config`.
- Interpolation: `t('Enabled on {{date}}.', { date })`.
- Plurals: `t('{{count}} permissions', { count })`. A key is plural when
  `en.json` spells it per category: add `"{{count}} permissions_one"` and
  `"{{count}} permissions_other"` to `en.json` by hand; the sync then keeps
  one bare key in `zh.json` (Chinese has a single form).
- `t(variable)` is only safe for keys written as `msg('…')` or `t('…')`
  somewhere: keys are found by scanning those literals.
- Backend errors arrive as `{code, message}` with an English message. The UI
  text per code lives in `MESSAGES` in `webui/src/lib/api-error.ts`; a new
  `ApiError` code that users can hit needs an entry there (via `msg`) and its
  key. Backend emails are Chinese only and are not part of these files.
- Dates: `useFormatDateTime()` from `@/lib/format`, or date-fns with
  `dateLocale(i18n.resolvedLanguage)` from `@/i18n/languages`. Never compare
  language codes at a call site (`=== 'zh' ? zhCN : enUS`).

## The sync and the tracked files

`pnpm i18n:sync` (from `webui/`, `scripts/i18n-sync.mjs`) derives everything
from the code; commit every file it changes:

- `locales/en.json`: one entry per key the code uses; a new key gets its own
  text (edit it when the English should read differently from the key).
- `locales/zh.json`: the same keys, in the same (sorted) order. A key with no
  translation yet gets the English text, so the UI shows English until it is
  translated.
- `locales/_reports/zh.untranslated.json`: every zh value still equal to the
  English one (names, codes and the like excepted). This is the translation
  to-do list; keep it empty for the default language before shipping.
- `locales/_extras/<lang>.extras.json`: keys the code no longer uses, with
  their text, kept instead of deleted. When the code uses a key again, the
  sync takes it back from here.
- `locales/_reports/_sync-report.json`: key, untranslated and extra counts.

`src/i18n/locales.test.ts` runs the same sync in memory and fails when the
committed files differ from its result, so a change to the text always shows
up in review as a diff of these files. It also fails when a translation drops
or adds a `{{placeholder}}`.

Edit the JSON files directly (translations, English wording, plural forms);
the sync normalizes order and formatting. Do not hand-edit `_reports`; edit
`_extras` only to delete text that should be gone for good.

## Workflow

1. Write the code with `t('…')` / `msg('…')`, keys in plain English.
2. `pnpm i18n:sync`. New keys land in `en.json` and `zh.json` and in
   `_reports/zh.untranslated.json`.
3. Translate each reported key in `zh.json` (guidelines below); for plurals
   also write the `_one` / `_other` English forms in `en.json`.
4. `pnpm i18n:sync` again until the report lists nothing you introduced.
5. `pnpm exec vitest run --browser.headless src/i18n` passes; commit the
   locale files, reports and extras with the code.

## Writing the Chinese

- Translate from the English key and the call site: is it a button, a menu
  item, a column header, a toast, a full sentence? Do not copy wording from
  the chat, a review or a task description into a value.
- One key, one meaning. When the same English word means two things, give one
  of them a distinct key: `View` is the table's column menu (视图), the row
  action is `View details` (查看).
- Address the user as 你, never 您. Keep it short and plain.
- Sentences use full-width punctuation (，。：？！); a sentence ending in `.`
  ends in `。`. Buttons, labels, titles and headers have no trailing
  punctuation. `…` for an ellipsis (`加载中…`).
- Put a space between Chinese and Latin letters, digits or placeholders:
  `8 到 128 个字符。`, `于 {{date}} 启用。`, `复制 ID`.
- Keep in English: product and brand names (Suno2API), codes and
  identifiers (`superadmin`, `user:read`), URLs, email addresses.
- Mind the space a value gets: buttons, headers, badges and menu items want
  the shortest clear wording.

| English | 中文 |
| --- | --- |
| account | 账号 |
| sign in / sign up / sign out | 登录 / 注册 / 退出登录 |
| Email (field) / email address, inbox | 电子邮件 / 邮箱 |
| password | 密码 |
| display name | 显示名称 |
| two-factor authentication | 双重身份验证 |
| recovery code | 恢复码 |
| role / permission | 角色 / 权限 |
| super administrator | 超级管理员 |
| built-in | 内置 |
| code (identifier) | 标识 |
| active / disabled (status) | 已启用 / 已停用 |
| enable / disable (action) | 启用 / 停用 |
| save changes / cancel / close | 保存更改 / 取消 / 关闭 |
| delete | 删除 |
| system settings / profile | 系统设置 / 个人资料 |
| Security & Access | 安全与访问 |
