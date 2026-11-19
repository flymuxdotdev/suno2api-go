import type { AccountTier, SunoAccount } from './types'

/*
 * Mock accounts until the backend serves them. Seeded so the page looks the
 * same on every load, and kept in memory so the page's actions (enable,
 * disable, delete, clear cooldown) stick until a reload. Remove with the
 * switch to the API.
 */

const MINUTE = 60_000
const HOUR = 60 * MINUTE
const DAY = 24 * HOUR

const GROUPS = [
  { id: 'g_1', name: 'Default' },
  { id: 'g_2', name: 'Premium' },
  { id: 'g_3', name: 'Partner' },
]

const PROXIES = [
  { id: 'p_1', name: 'US West 01', display: 'socks5://203.0.113.21:1080' },
  { id: 'p_2', name: 'US West 02', display: 'socks5://203.0.113.22:1080' },
  { id: 'p_3', name: 'JP Tokyo 01', display: 'http://198.51.100.10:3128' },
  { id: 'p_4', name: 'SG 01', display: 'http://198.51.100.40:8080' },
]

const PLAN: Record<AccountTier, { limit: number }> = {
  free: { limit: 50 },
  pro: { limit: 2_500 },
  premier: { limit: 10_000 },
}

const NOTES = [
  '',
  '',
  'Bought 2026-10',
  'Main batch',
  'Backup',
  '',
  'Partner pool',
  '',
]

/** mulberry32: a small seeded PRNG. */
function random(seed: number) {
  let a = seed
  return () => {
    a = (a + 0x6d2b79f5) | 0
    let t = Math.imul(a ^ (a >>> 15), 1 | a)
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296
  }
}

function build(now: number): SunoAccount[] {
  const rnd = random(42)
  const pick = <T>(items: T[]) => items[Math.floor(rnd() * items.length)]

  return Array.from({ length: 36 }, (_, i): SunoAccount => {
    const n = i + 1
    const tier: AccountTier =
      n % 7 === 0 ? 'free' : n % 3 === 0 ? 'premier' : 'pro'
    const limit = PLAN[tier].limit
    const used = Math.round(limit * (tier === 'free' ? rnd() : rnd() * 0.95))

    // A spread of states across the pool.
    const disabled = n === 9 || n === 23
    const error = n === 14 || n === 31
    const cooling = n === 4 || n === 17 || n === 27
    const pastDue = n === 11
    const exhausted = n === 20 || n === 35

    const monthlyUsage = exhausted || pastDue ? limit : used
    const credits = exhausted || pastDue ? 0 : limit - monthlyUsage
    const lastUsed = disabled
      ? now - (3 + rnd() * 10) * DAY
      : now - rnd() * HOUR
    const failures = Math.round(rnd() * 40) + (error ? 60 : 0)
    const successes = Math.round(200 + rnd() * 2400)

    return {
      id: `acc_${String(n).padStart(3, '0')}`,
      name:
        tier === 'free' ? `trial-${n}` : `studio-${String(n).padStart(2, '0')}`,
      note: pick(NOTES),
      status: disabled ? 'disabled' : error ? 'error' : 'active',
      statusMessage: error
        ? n === 14
          ? 'Refresh token is no longer valid'
          : 'Suno returned 403: account suspended'
        : null,
      cooldownUntil: cooling
        ? new Date(now + (2 + rnd() * 12) * MINUTE).toISOString()
        : null,
      cooldownReason: cooling
        ? n === 17
          ? 'Captcha required'
          : 'Rate limited (429)'
        : null,
      tier,
      billing:
        n === 31
          ? null
          : {
              credits,
              monthlyUsage,
              monthlyLimit: limit,
              isPastDue: pastDue,
              replenish:
                tier === 'free'
                  ? { credits: 10, intervalSecs: 4 * 3600 }
                  : null,
              fetchedAt: new Date(now - rnd() * 3 * MINUTE).toISOString(),
            },
      billingError: n === 31 ? 'Billing request failed: 403' : null,
      priority: tier === 'premier' ? 10 : tier === 'pro' ? 5 : 0,
      weight: tier === 'premier' ? 3 : 1,
      group:
        tier === 'premier' ? GROUPS[1] : n % 5 === 0 ? GROUPS[2] : GROUPS[0],
      proxy: n % 8 === 0 ? null : PROXIES[n % PROXIES.length],
      tokenExpiresAt: new Date(now + (5 + rnd() * 50) * MINUTE).toISOString(),
      lastUsedAt: new Date(lastUsed).toISOString(),
      createdAt: new Date(now - (5 + n * 1.7) * DAY).toISOString(),
      successCount: successes,
      failureCount: failures,
      health: Array.from({ length: 20 }, () => {
        if (disabled || rnd() < 0.12) return null
        if (error) return rnd() * 0.4
        return cooling ? 0.55 + rnd() * 0.4 : 0.86 + rnd() * 0.14
      }),
      todayTasks: disabled ? 0 : Math.round(rnd() * 160),
      rpm: disabled || error ? 0 : Math.round(rnd() * 6),
    }
  })
}

let store: SunoAccount[] | null = null

/** The mock pool, built on first use. */
export function mockAccounts(): SunoAccount[] {
  store ??= build(Date.now())
  return store
}

/** Applies a change to the mock pool (stands in for a mutation). */
export function updateMockAccounts(
  ids: string[],
  change: (account: SunoAccount) => SunoAccount | null
) {
  const wanted = new Set(ids)
  store = mockAccounts().flatMap((account) => {
    if (!wanted.has(account.id)) return [account]
    const next = change(account)
    return next ? [next] : []
  })
}
