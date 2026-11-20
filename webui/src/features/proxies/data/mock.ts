import { mockAccounts } from '@/features/accounts/data/mock'
import { PROXY_SEEDS } from './seeds'
import type { Proxy, ProxyCheck, ProxyInput } from './types'

/*
 * Mock proxies until the backend serves them. Seeded, kept in memory so the
 * page's actions stick until a reload; account counts come from the
 * accounts mock. Remove with the switch to the API.
 */

const DAY = 86_400_000

const GEO: Record<string, [country: string, city: string]> = {
  p_1: ['US', 'Los Angeles'],
  p_2: ['US', 'Los Angeles'],
  p_3: ['JP', 'Tokyo'],
  p_4: ['SG', 'Singapore'],
  p_5: ['US', 'New York'],
  p_6: ['DE', 'Frankfurt'],
  p_7: ['GB', 'London'],
  p_8: ['HK', 'Hong Kong'],
  p_9: ['US', 'Los Angeles'],
  p_10: ['US', 'Dallas'],
}

type StoredProxy = Omit<Proxy, 'accountCount'>

/** A made-up check: the exit IP is the host, as for a datacenter proxy. */
function fakeCheck(p: Pick<Proxy, 'id' | 'host'>, now: number): ProxyCheck {
  const failing = p.id === 'p_8'
  const captcha = p.id === 'p_10' || p.id === 'p_6'
  const [country, city] = GEO[p.id] ?? ['US', 'Unknown']
  return failing
    ? {
        ok: false,
        latencyMs: null,
        exitIp: null,
        country: null,
        city: null,
        suno: null,
        error: 'Connection timed out after 8s',
        checkedAt: new Date(now).toISOString(),
      }
    : {
        ok: true,
        latencyMs:
          80 + Math.round(Math.random() * (country === 'US' ? 120 : 380)),
        exitIp: p.host,
        country,
        city,
        suno: captcha ? 'captcha' : 'ok',
        error: null,
        checkedAt: new Date(now).toISOString(),
      }
}

function build(now: number): StoredProxy[] {
  return PROXY_SEEDS.map((seed, i) => ({
    ...seed,
    hasAuth: seed.username !== null,
    status:
      seed.id === 'p_9'
        ? 'disabled'
        : seed.id === 'p_10'
          ? 'expired'
          : 'active',
    check:
      seed.id === 'p_9' ? null : fakeCheck(seed, now - (i + 1) * 4 * 60_000),
    maxAccounts: i < 4 ? 10 : 3,
    expiresAt:
      seed.id === 'p_10'
        ? new Date(now - 2 * DAY).toISOString()
        : seed.id === 'p_4'
          ? new Date(now + 5 * DAY).toISOString()
          : i % 3 === 0
            ? null
            : new Date(now + (40 + i * 11) * DAY).toISOString(),
    fallback: i < 2 ? 'backup' : i === 3 ? 'direct' : 'none',
    backupProxyId: i < 2 ? 'p_9' : null,
    note: i === 6 ? 'Residential, slower' : '',
    createdAt: new Date(now - (60 - i * 4) * DAY).toISOString(),
  }))
}

let store: StoredProxy[] | null = null
const stored = () => (store ??= build(Date.now()))

/** Proxies with how many accounts use each, read live from the accounts. */
export function mockProxies(): Proxy[] {
  const counts = new Map<string, number>()
  for (const a of mockAccounts())
    if (a.proxy) counts.set(a.proxy.id, (counts.get(a.proxy.id) ?? 0) + 1)
  return stored().map((p) => ({ ...p, accountCount: counts.get(p.id) ?? 0 }))
}

/** The accounts bound to a proxy, for the accounts dialog. */
export function mockProxyAccounts(id: string) {
  return mockAccounts().filter((a) => a.proxy?.id === id)
}

function fromInput(input: ProxyInput) {
  return {
    name: input.name,
    protocol: input.protocol,
    host: input.host,
    port: input.port,
    username: input.username || null,
    maxAccounts: input.maxAccounts,
    expiresAt: input.expiresAt,
    fallback: input.fallback,
    backupProxyId: input.fallback === 'backup' ? input.backupProxyId : null,
    note: input.note,
  }
}

export function addMockProxies(inputs: ProxyInput[]) {
  const now = Date.now()
  const added: StoredProxy[] = inputs.map((input, i) => ({
    id: `p_new_${now}_${i}`,
    ...fromInput(input),
    hasAuth: input.username !== '',
    status: 'active',
    check: null,
    createdAt: new Date(now).toISOString(),
  }))
  store = [...added, ...stored()]
  return added.length
}

export function editMockProxy(id: string, input: ProxyInput) {
  store = stored().map((p) =>
    p.id === id
      ? {
          ...p,
          ...fromInput(input),
          hasAuth:
            input.username !== '' && (p.hasAuth || input.password !== ''),
        }
      : p
  )
}

/** Deletes the proxies no account uses; returns how many were skipped. */
export function deleteMockProxies(ids: string[]) {
  const inUse = new Set(
    mockProxies()
      .filter((p) => p.accountCount > 0)
      .map((p) => p.id)
  )
  const wanted = new Set(ids.filter((id) => !inUse.has(id)))
  store = stored().filter((p) => !wanted.has(p.id))
  return { deleted: wanted.size, skipped: ids.length - wanted.size }
}

export function setMockProxiesStatus(
  ids: string[],
  status: 'active' | 'disabled'
) {
  const wanted = new Set(ids)
  store = stored().map((p) => (wanted.has(p.id) ? { ...p, status } : p))
}

/** Checks the proxies again; returns their new results. */
export function testMockProxies(ids: string[]) {
  const wanted = new Set(ids)
  const now = Date.now()
  store = stored().map((p) =>
    wanted.has(p.id) ? { ...p, check: fakeCheck(p, now) } : p
  )
  return stored().filter((p) => wanted.has(p.id))
}
