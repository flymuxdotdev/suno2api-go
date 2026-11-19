import type { SunoAccount } from '../data/types'

/**
 * Downloads the accounts as JSON. The mock has no tokens to include; the
 * real export will carry each account's credentials, so it needs its own
 * permission once the backend serves it.
 */
export function downloadAccounts(accounts: SunoAccount[], now = new Date()) {
  const rows = accounts.map((a) => ({
    name: a.name,
    note: a.note,
    type: a.authType,
    clientId: a.mcp?.clientId ?? null,
    plan: a.tier,
    status: a.status,
    group: a.group?.name ?? null,
    priority: a.priority,
    weight: a.weight,
    proxy: a.proxy?.display ?? null,
    createdAt: a.createdAt,
  }))
  const blob = new Blob([JSON.stringify(rows, null, 2)], {
    type: 'application/json',
  })
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = `suno-accounts-${now.toISOString().slice(0, 10)}.json`
  link.click()
  URL.revokeObjectURL(url)
  return rows.length
}
