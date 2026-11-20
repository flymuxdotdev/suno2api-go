import { groupRef } from '@/features/groups/data/store'
import type { ApiKey, ApiKeyInput, IssuedKey } from './types'

/*
 * Mock keys until the backend serves them. Seeded, kept in memory so the
 * page's actions stick until a reload. Remove with the switch to the API.
 */

const DAY = 86_400_000

const SEEDS: [name: string, description: string, groupIdx: number | null][] = [
  ['Studio web', 'Main web app', null],
  ['Batch jobs', 'Nightly playlist renders', 0],
  ['Partner API', 'Reseller, invoiced monthly', 2],
  ['Mobile app', 'iOS and Android', null],
  ['Discord bot', '', 0],
  ['Video editor plugin', 'Background music', 1],
  ['Staging', 'Test environment', 0],
  ['Podcast intros', '', 1],
  ['Hackathon team', 'Expires after the event', 0],
  ['QA smoke tests', 'CI checks', 0],
  ['Demo site', '', null],
  ['Jingle shop', 'Ad jingles, trial', 2],
  ['Load test', '', 0],
  ['Legacy client', 'Old SDK, to migrate', null],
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

const HEX = '0123456789abcdef'
function secret(rnd: () => number = Math.random) {
  return `sk-${Array.from({ length: 40 }, () => HEX[Math.floor(rnd() * 16)]).join('')}`
}
const mask = (key: string) => `sk-…${key.slice(-4)}`

function build(now: number): ApiKey[] {
  const rnd = random(7)
  return SEEDS.map(([name, description, groupIdx], i) => {
    const calls = Math.round(80 + rnd() * 9000 * (1 / (i + 1)) ** 0.6)
    const successful = Math.round(calls * (0.9 + rnd() * 0.08))
    const byCalls = i % 4 === 2
    const credits = successful * 10
    return {
      id: `key_${String(i + 1).padStart(2, '0')}`,
      name,
      description,
      maskedKey: mask(secret(rnd)),
      disabled: name === 'Legacy client' || name === 'Load test',
      group: groupIdx === null ? null : groupRef(`g_${groupIdx + 1}`),
      billingMode: byCalls ? 'calls' : 'credits',
      creditLimit: byCalls
        ? null
        : i % 3 === 0
          ? null
          : Math.ceil((credits * (1.05 + rnd())) / 1000) * 1000,
      callLimit: byCalls
        ? Math.ceil((successful * (1.1 + rnd())) / 100) * 100
        : null,
      totalCalls: calls,
      successfulCalls: successful,
      songs: Math.round(successful * 1.9),
      credits,
      createdAt: new Date(now - (20 + i * 9) * DAY).toISOString(),
      lastUsedAt:
        name === 'Legacy client'
          ? new Date(now - 40 * DAY).toISOString()
          : new Date(now - rnd() * 3 * DAY).toISOString(),
    }
  })
}

let store: ApiKey[] | null = null

export function mockKeys(): ApiKey[] {
  store ??= build(Date.now())
  return store
}

export function updateMockKeys(
  ids: string[],
  change: (key: ApiKey) => ApiKey | null
) {
  const wanted = new Set(ids)
  store = mockKeys().flatMap((key) => {
    if (!wanted.has(key.id)) return [key]
    const next = change(key)
    return next ? [next] : []
  })
}

function applyInput(key: ApiKey, input: ApiKeyInput): ApiKey {
  return {
    ...key,
    name: input.name,
    description: input.description,
    group: groupRef(input.groupId),
    billingMode: input.billingMode,
    creditLimit: input.billingMode === 'credits' ? input.limit : null,
    callLimit: input.billingMode === 'calls' ? input.limit : null,
  }
}

export function createMockKey(input: ApiKeyInput): IssuedKey {
  const key = secret()
  const id = `key_new_${Date.now()}`
  const created = applyInput(
    {
      id,
      name: '',
      description: '',
      maskedKey: mask(key),
      disabled: false,
      group: null,
      billingMode: 'credits',
      creditLimit: null,
      callLimit: null,
      totalCalls: 0,
      successfulCalls: 0,
      songs: 0,
      credits: 0,
      createdAt: new Date().toISOString(),
      lastUsedAt: null,
    },
    input
  )
  store = [created, ...mockKeys()]
  return { id, name: created.name, key }
}

export function editMockKey(id: string, input: ApiKeyInput) {
  updateMockKeys([id], (key) => applyInput(key, input))
}

/** A new secret for the key; the old one stops working. */
export function rotateMockKey(id: string): IssuedKey | null {
  const key = secret()
  let name: string | null = null
  updateMockKeys([id], (k) => {
    name = k.name
    return { ...k, maskedKey: mask(key) }
  })
  return name === null ? null : { id, name, key }
}
