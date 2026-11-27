import type { SunoAccount } from '../data/types'

/**
 * Downloads the account list (names, plan, status, group, scheduling and
 * proxy) as JSON. It carries no credentials, so it cannot be imported back.
 */
export function downloadAccounts(accounts: SunoAccount[], now = new Date()) {
  const rows = accounts.map((a) => ({
    name: a.name,
    note: a.note,
    type: a.authType,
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
  // Revoking at once can cancel the download in some browsers.
  setTimeout(() => URL.revokeObjectURL(url), 0)
  return rows.length
}
