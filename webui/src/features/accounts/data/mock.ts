import type { AccountModel, AccountTier, SunoAccount } from './types'

/*
 * Mock accounts until the backend serves them. Seeded so the page looks the
 * same on every load, and kept in memory so the page's actions (enable,
 * disable, delete, clear cooldown) stick until a reload. Remove with the
 * switch to the API.
 */

const MINUTE = 60_000
const HOUR = 60 * MINUTE
const DAY = 24 * HOUR

export const GROUPS = [
  { id: 'g_1', name: 'Default' },
  { id: 'g_2', name: 'Premium' },
  { id: 'g_3', name: 'Partner' },
]

export const PROXIES = [
  { id: 'p_1', name: 'US West 01', display: 'socks5://203.0.113.21:1080' },
  { id: 'p_2', name: 'US West 02', display: 'socks5://203.0.113.22:1080' },
  { id: 'p_3', name: 'JP Tokyo 01', display: 'http://198.51.100.10:3128' },
  { id: 'p_4', name: 'SG 01', display: 'http://198.51.100.40:8080' },
]

const MCP_SCOPES = [
  'api:v0',
  'credits:spend',
  'download',
  'library:read',
  'library:search',
  'library:write',
  'offline_access',
  'profile:read',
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

// Newest first; each plan unlocks the versions down to its own.
// Newest first; each plan unlocks the versions down to its own.
type CatalogModel = Omit<AccountModel, 'isDefault'> & { from: AccountTier }
const MODELS: CatalogModel[] = [
  {
    name: 'suno-v5.5-turbo',
    mv: 'chirp-fenix',
    label: 'Suno v5.5 Turbo',
    description: 'Newest model: fastest, richest vocals and mixes',
    from: 'premier',
  },
  {
    name: 'suno-v5',
    mv: 'chirp-crow',
    label: 'Suno v5',
    description: 'Studio-quality audio and more natural vocals',
    from: 'pro',
  },
  {
    name: 'suno-v4.5-plus',
    mv: 'chirp-bluejay',
    label: 'Suno v4.5+',
    description: 'Richer sound, plus covers and adding vocals',
    from: 'pro',
  },
  {
    name: 'suno-v4.5-all',
    mv: 'chirp-auk-turbo',
    label: 'Suno v4.5-all',
    description: 'The best model on the free plan',
    from: 'free',
  },
  {
    name: 'suno-v4.5',
    mv: 'chirp-auk',
    label: 'Suno v4.5',
    description: 'Wider genres and better prompt following',
    from: 'pro',
  },
  {
    name: 'suno-v4',
    mv: 'chirp-v4',
    label: 'Suno v4',
    description: 'Older model with cleaner audio than v3.5',
    from: 'free',
  },
]
const RANK: Record<AccountTier, number> = { free: 0, pro: 1, premier: 2 }

function modelsFor(tier: AccountTier): AccountModel[] {
  return MODELS.filter((m) => RANK[m.from] <= RANK[tier]).map(
    ({ from: _from, ...model }, i) => ({ ...model, isDefault: i === 0 })
  )
}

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

    // A handful of accounts use the official MCP grant.
    const mcp = n % 5 === 3

    return {
      id: `acc_${String(n).padStart(3, '0')}`,
      authType: mcp ? 'mcp' : 'oauth',
      mcp: mcp
        ? { clientId: `client_${(n * 7919).toString(36)}`, scopes: MCP_SCOPES }
        : null,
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
              visualCredits:
                tier === 'premier'
                  ? 300 + Math.round(rnd() * 200)
                  : tier === 'pro'
                    ? Math.round(rnd() * 120)
                    : 0,
              downloadsRemaining:
                tier === 'free'
                  ? 0
                  : Math.round(rnd() * (tier === 'premier' ? 100 : 40)),
              billingPeriod:
                tier === 'free' ? null : n % 4 === 0 ? 'year' : 'month',
              nextBillingAt:
                tier === 'free'
                  ? null
                  : new Date(now + (2 + n * 0.8) * DAY).toISOString(),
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
      refreshFailureCount: error
        ? 3 + Math.floor(rnd() * 5)
        : n % 6 === 0
          ? 1
          : 0,
      position: n,
      health: Array.from({ length: 20 }, () => {
        if (disabled || rnd() < 0.12) return null
        if (error) return rnd() * 0.4
        return cooling ? 0.55 + rnd() * 0.4 : 0.86 + rnd() * 0.14
      }),
      models: n === 31 ? [] : modelsFor(tier),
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

/**
 * Adds an imported account. Suno fills in the rest on the first refresh:
 * the name falls back to a short label, and billing and models come with
 * the first billing fetch.
 */
export function addMockAccount(input: {
  authType: SunoAccount['authType']
  clientId: string | null
  group: SunoAccount['group']
  weight: number
  proxy: SunoAccount['proxy']
}): SunoAccount {
  const now = Date.now()
  const pool = mockAccounts()
  const n = pool.length + 1
  const account: SunoAccount = {
    id: `acc_new_${now}`,
    authType: input.authType,
    mcp: input.clientId
      ? { clientId: input.clientId, scopes: MCP_SCOPES }
      : null,
    name: `account-${String(n).padStart(2, '0')}`,
    note: '',
    status: 'active',
    statusMessage: null,
    cooldownUntil: null,
    cooldownReason: null,
    tier: 'free',
    billing: null,
    billingError: null,
    priority: 0,
    weight: input.weight,
    group: input.group,
    proxy: input.proxy,
    tokenExpiresAt: new Date(now + 60 * MINUTE).toISOString(),
    lastUsedAt: null,
    createdAt: new Date(now).toISOString(),
    successCount: 0,
    failureCount: 0,
    refreshFailureCount: 0,
    position: Math.min(0, ...pool.map((a) => a.position)) - 1,
    health: Array.from({ length: 20 }, () => null),
    models: [],
    todayTasks: 0,
    rpm: 0,
  }
  store = [account, ...pool]
  return account
}

/** Puts `ids` in this order at the positions they held (a drag). */
export function reorderMockAccounts(ids: string[]) {
  const byId = new Map(mockAccounts().map((a) => [a.id, a]))
  const slots = ids
    .map((id) => byId.get(id)?.position)
    .filter((p): p is number => p !== undefined)
    .sort((a, b) => a - b)
  const next = new Map(ids.map((id, i) => [id, slots[i]]))
  store = mockAccounts().map((a) =>
    next.has(a.id) ? { ...a, position: next.get(a.id)! } : a
  )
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
