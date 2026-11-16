---
name: i18n
description: >-
  Add, change, translate or remove user-facing text in the SubStudio web
  console (webui/src/i18n/locales/{zh,en}). Use for any task that writes UI
  copy — t('...'), msg('...'), i18n.t, useTranslation, button / label / menu /
  toast / dialog / placeholder / validation / empty-state text, a backend error
  code shown in the UI — or touches locale files, missing or unused keys, or
  translations, even a single key. Load and follow it before editing any
  locale file.
---

# Web console i18n

## How the text is wired

- Two languages: `zh` (default and fallback) and `en`. Keys are the English
  source text.
- Files: `webui/src/i18n/locales/{zh,en}/<area>.json`, flat maps. An area is a
  feature (`account`, `auth`, `proxy`, `roles`, `system`, `users`); strings
  used by more than one feature or by shared components go in `common.json`.
  A key lives in exactly one area, the same one in both languages. A new
  feature gets its area from `pnpm i18n new <area>`.
- In components: `const { t } = useTranslation()` in each component that shows
  text (not passed down from a parent), then `t('Key')`.
- In static data (nav items, option lists, label maps): wrap the literal in
  `msg('Key')` from `@/i18n/msg` and translate where it renders, `t(item.title)`.
- Outside React, e.g. zod messages: resolve lazily so the text follows a
  language switch — `{ error: () => i18n.t('Key') }` with `i18n` from
  `@/i18n/config`.
- Interpolation: `t('Enabled on {{date}}.', { date })`. Plurals:
  `t('{{count}} permissions', { count })` with `en` keys `…_one` / `…_other`
  and a single `zh` key (bare or `…_other`).
- `t(variable)` is only safe for keys written as `msg('…')` or `t('…')`
  somewhere; the locale test finds keys by scanning those literals.
- Backend errors arrive as `{code, message}` with an English message. The UI
  text per code lives in `MESSAGES` in `webui/src/lib/api-error.ts`; a new
  `ApiError` code that users can hit needs an entry there (via `msg`) and its
  key. Backend emails (`src/substudio/mail/templates.py`) are Chinese only and are
  not part of these files.
- Dates: `useFormatDateTime()` from `@/lib/format`, or date-fns with
  `dateLocale(i18n.resolvedLanguage)` from `@/i18n/languages`. Never compare
  language codes at a call site (`=== 'zh' ? zhCN : enUS`).

## Locale files change only through the script

Do not edit `locales/*.json` with Edit, Write, sed or an ad-hoc script, not
even for one key. `pnpm i18n` (`webui/scripts/i18n.mjs`) writes `zh` and `en`
together, refuses a key that already lives in another area, a missing
translation or a lost `{{placeholder}}`, and keeps every file in code-unit
order (the locale test fails on any other order). Run from `webui/`:

```bash
pnpm i18n set roles <<'EOF'
{
  "Duplicate role": {"zh": "复制角色"},
  "{{count}} roles selected_one": {"en": "{{count}} role selected"},
  "{{count}} roles selected_other": {"en": "{{count}} roles selected", "zh": "已选 {{count}} 个角色"}
}
EOF
pnpm i18n remove "Old key" "Another old key"   # all areas, both languages, plural forms too
pnpm i18n sort
pnpm i18n new billing                          # an empty area, both languages
```

`en` defaults to the key itself; plural forms need their `en` spelled out.
The script does not translate: think each value through first (below).

## Workflow

1. Write the code with `t('…')` / `msg('…')`, keys in plain English.
2. `pnpm exec vitest run src/i18n` lists every key used in code but missing,
   with its file, and every key no longer used.
3. Pick the area from the file the key is used in (`common` if it is shared).
4. Translate (guidelines below) and write with `pnpm i18n set <area>`.
5. `pnpm i18n remove` the keys the change left unused.
6. Re-run `pnpm exec vitest run src/i18n` until it passes; it also checks that
   zh and en match and that placeholders survive.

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
- Keep in English: product and brand names (SubStudio), codes and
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
