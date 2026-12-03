import { SUNO_OPERATIONS, type SunoOperation } from '@/lib/suno'
import { mockAccounts } from '@/features/accounts/data/mock'
import { mockKeys } from '@/features/api-keys/data/mock'
import type {
  UsageAttempt,
  UsageClip,
  UsageErrorType,
  UsageFilters,
  UsageLog,
  UsageRange,
} from './types'

/*
 * Mock usage log until the backend records calls. Seeded, so it reads the
 * same on every render; times end now so it looks live. The keys and
 * accounts are the ones the keys and accounts pages show. Remove with the
 * switch to the API.
 */

const MINUTE = 60_000
const HOUR = 60 * MINUTE
const DAY = 24 * HOUR
const COUNT = 1_200

const RANGE_MS: Record<UsageRange, number> = {
  '1h': HOUR,
  '24h': DAY,
  '7d': 7 * DAY,
  '30d': 30 * DAY,
}

const MODELS: [string, number][] = [
  ['suno-v5.5-turbo', 34],
  ['suno-v5', 27],
  ['suno-v4.5-plus', 18],
  ['suno-v4.5-all', 10],
  ['suno-v4.5', 7],
  ['suno-v4', 4],
]

const OPERATION_WEIGHT: Record<SunoOperation, number> = {
  generate: 56,
  extend: 12,
  full_song: 4,
  infill: 4,
  add_vocals: 3,
  add_instrumental: 3,
  cover: 10,
  lyrics: 9,
  stems: 6,
  midi: 3,
  export: 4,
  upload: 2,
  midi_upload: 1,
  sounds: 3,
  speech: 2,
  test_generate: 2,
  voice_enroll: 2,
  voice_rebind: 1,
}

type OperationShape = {
  endpoint: string
  clips: number
  credits: number
  /** Typical duration range, seconds. */
  seconds: [number, number]
  /** Long-running: a task the client polls. */
  task: boolean
}

const OPERATION_SHAPE: Record<SunoOperation, OperationShape> = {
  generate: {
    endpoint: 'POST /api/v1/generate',
    clips: 2,
    credits: 10,
    seconds: [55, 190],
    task: true,
  },
  extend: {
    endpoint: 'POST /api/v1/extend',
    clips: 2,
    credits: 10,
    seconds: [60, 200],
    task: true,
  },
  full_song: {
    endpoint: 'POST /v0/audio/{id}/full-song',
    clips: 1,
    credits: 0,
    seconds: [15, 60],
    task: true,
  },
  infill: {
    endpoint: 'POST /v0/audio/{id}/infill',
    clips: 2,
    credits: 10,
    seconds: [30, 120],
    task: true,
  },
  add_vocals: {
    endpoint: 'POST /v0/audio/{id}/vocals',
    clips: 2,
    credits: 10,
    seconds: [30, 120],
    task: true,
  },
  add_instrumental: {
    endpoint: 'POST /v0/audio/{id}/instrumental',
    clips: 2,
    credits: 10,
    seconds: [30, 120],
    task: true,
  },
  cover: {
    endpoint: 'POST /api/v1/cover',
    clips: 2,
    credits: 10,
    seconds: [60, 210],
    task: true,
  },
  stems: {
    endpoint: 'POST /v0/audio/{id}/stems',
    clips: 2,
    credits: 10,
    seconds: [40, 130],
    task: true,
  },
  midi: {
    endpoint: 'POST /v0/audio/{id}/midi',
    clips: 0,
    credits: 10,
    seconds: [10, 40],
    task: false,
  },
  sounds: {
    endpoint: 'POST /v0/sounds',
    clips: 4,
    credits: 5,
    seconds: [20, 60],
    task: true,
  },
  speech: {
    endpoint: 'POST /v0/speech',
    clips: 2,
    credits: 10,
    seconds: [15, 50],
    task: true,
  },
  lyrics: {
    endpoint: 'POST /api/v1/lyrics',
    clips: 0,
    credits: 0,
    seconds: [3, 9],
    task: false,
  },
  export: {
    endpoint: 'POST /api/v1/export/wav',
    clips: 0,
    credits: 0,
    seconds: [4, 22],
    task: false,
  },
  upload: {
    endpoint: 'POST /v0/audio/uploads',
    clips: 1,
    credits: 0,
    seconds: [10, 60],
    task: true,
  },
  midi_upload: {
    endpoint: 'POST /v0/midi/uploads',
    clips: 0,
    credits: 0,
    seconds: [3, 15],
    task: true,
  },
  test_generate: {
    endpoint: 'POST /api/admin/suno/accounts/{id}/test-generate/stream',
    clips: 2,
    credits: 10,
    seconds: [15, 45],
    task: true,
  },
  voice_enroll: {
    endpoint: 'POST /v0/voices/recordings',
    clips: 0,
    credits: 0,
    seconds: [20, 45],
    task: false,
  },
  voice_rebind: {
    endpoint: 'suno:voice_bind',
    clips: 0,
    credits: 0,
    seconds: [90, 280],
    task: true,
  },
}

/** The account's faults: these move a call to the next account. */
const ACCOUNT_FAULTS: [UsageErrorType, number][] = [
  ['rate_limited', 30],
  ['captcha', 20],
  ['out_of_credits', 20],
  ['upstream_error', 15],
  ['network', 10],
  ['auth_failed', 5],
]

const FINAL_FAILURES: [UsageErrorType, number][] = [
  ['content_rejected', 22],
  ['bad_request', 16],
  ['generation_failed', 14],
  ['rate_limited', 9],
  ['captcha', 8],
  ['out_of_credits', 8],
  ['network', 7],
  ['no_account', 6],
]

const ERROR: Record<UsageErrorType, { http: number | null; message: string }> =
  {
    rate_limited: { http: 429, message: 'Too many requests, slow down' },
    captcha: { http: 403, message: 'hCaptcha challenge required' },
    out_of_credits: {
      http: 402,
      message: 'Insufficient credits for this generation',
    },
    auth_failed: {
      http: 401,
      message: 'Session expired: refresh token rejected',
    },
    upstream_error: { http: 503, message: 'Service temporarily unavailable' },
    network: {
      http: null,
      message: 'proxy connect: dial tcp 203.0.113.24:1080: i/o timeout',
    },
    bad_request: {
      http: 400,
      message: 'prompt: must be at most 3000 characters',
    },
    content_rejected: {
      http: 422,
      message: 'Lyrics mention an artist or copyrighted material',
    },
    generation_failed: {
      http: 200,
      message: 'Suno reported the clips as failed (error_type: generation)',
    },
    no_account: {
      http: null,
      message: 'No account in the key’s group can take calls right now',
    },
  }

const TITLES = [
  'Neon Rain',
  'Paper Planes at Dawn',
  'Midnight Ferry',
  'Velvet Static',
  'Coastline Radio',
  'Glass Garden',
  'Summer in Reverse',
  'Iron Lullaby',
  'Golden Hour Drive',
  'Lanterns',
  'Echo Valley',
  'Cloud Atlas Waltz',
  'Signal Fire',
  'Low Tide',
  'Copper Sky',
  'Satellite Hearts',
]

const AGENTS = [
  'python-requests/2.32.3',
  'node-fetch/3.3.2',
  'SunoStudio/2.4.1 (iOS 18.1)',
  'curl/8.7.1',
  'axios/1.7.7',
  'Go-http-client/2.0',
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

function weighted<T>(rnd: () => number, items: [T, number][]): T {
  const total = items.reduce((n, [, w]) => n + w, 0)
  let r = rnd() * total
  for (const [item, w] of items) {
    r -= w
    if (r <= 0) return item
  }
  return items[items.length - 1][0]
}

const hex = (rnd: () => number, len: number) =>
  Array.from({ length: len }, () => Math.floor(rnd() * 16).toString(16)).join(
    ''
  )

let store: UsageLog[] | null = null

function build(now: number): UsageLog[] {
  const rnd = random(20261120)
  const keys = mockKeys().filter((k) => !k.disabled)
  const accounts = mockAccounts().filter((a) => a.status === 'active')
  const keyWeights = keys.map((k, i): [typeof k, number] => [k, 1 / (i + 1.5)])
  const pickAccount = () => accounts[Math.floor(rnd() * accounts.length)]
  const operations = SUNO_OPERATIONS.map((o): [SunoOperation, number] => [
    o,
    OPERATION_WEIGHT[o],
  ])
  const ips = Array.from(
    { length: 24 },
    () =>
      `${[203, 198, 100][Math.floor(rnd() * 3)]}.${Math.floor(rnd() * 255)}.${Math.floor(rnd() * 255)}.${Math.floor(rnd() * 255)}`
  )

  const logs: UsageLog[] = []
  // Denser towards now, like real traffic over a growing month.
  for (let i = 0; i < COUNT; i++) {
    const at = now - Math.pow(rnd(), 1.6) * 30 * DAY
    const key = weighted(rnd, keyWeights)
    const operation = weighted(rnd, operations)
    const shape = OPERATION_SHAPE[operation]
    const model =
      operation === 'lyrics' || operation === 'export'
        ? 'suno-lyrics'
        : weighted(rnd, MODELS)
    const seconds =
      shape.seconds[0] + rnd() * (shape.seconds[1] - shape.seconds[0])
    const running = shape.task && now - at < seconds * 1000

    const failed = !running && rnd() < 0.07
    const failure = failed ? weighted(rnd, FINAL_FAILURES) : null
    const failover =
      failure === 'rate_limited' ||
      failure === 'captcha' ||
      failure === 'out_of_credits' ||
      failure === 'network' ||
      rnd() < 0.1

    // The attempts: account faults move the call on; the last one decides.
    const attempts: UsageAttempt[] = []
    if (failure !== 'no_account') {
      const tries = failover ? 2 + (rnd() < 0.3 ? 1 : 0) : 1
      for (let n = 1; n <= tries; n++) {
        const last = n === tries
        const outcome: UsageAttempt['outcome'] = !last
          ? weighted(rnd, ACCOUNT_FAULTS)
          : (failure ?? 'success')
        const account = pickAccount()
        attempts.push({
          n,
          accountId: account.id,
          accountName: account.name,
          outcome,
          httpStatus: outcome === 'success' ? 200 : ERROR[outcome].http,
          durationMs:
            outcome === 'success'
              ? Math.round(shape.task ? 800 + rnd() * 1500 : seconds * 1000)
              : Math.round(outcome === 'network' ? 10_000 : 200 + rnd() * 900),
          error: outcome === 'success' ? null : ERROR[outcome].message,
        })
      }
    }
    const final = attempts.length ? attempts[attempts.length - 1] : null

    const clips: UsageClip[] =
      failure && failure !== 'generation_failed'
        ? []
        : Array.from({ length: shape.clips }, (_, c) => ({
            id: `${hex(rnd, 8)}-${hex(rnd, 4)}-${hex(rnd, 4)}-${hex(rnd, 4)}-${hex(rnd, 12)}`,
            title:
              operation === 'stems'
                ? c === 0
                  ? 'Vocals'
                  : 'Instrumental'
                : TITLES[Math.floor(rnd() * TITLES.length)],
            durationSec:
              running || failure ? null : Math.round(90 + rnd() * 150),
            status: failure ? 'error' : running ? 'streaming' : 'complete',
          }))

    logs.push({
      id: `req_${hex(rnd, 20)}`,
      taskId:
        shape.task &&
        attempts.some(
          (a) => a.outcome === 'success' || a.outcome === 'generation_failed'
        )
          ? `task_${hex(rnd, 16)}`
          : null,
      at: new Date(at).toISOString(),
      keyId: key.id,
      keyName: key.name,
      operation,
      model,
      endpoint: shape.endpoint,
      status: running ? 'running' : failure ? 'failed' : 'success',
      errorType: failure,
      errorMessage: failure ? ERROR[failure].message : null,
      accountId: final?.accountId ?? null,
      accountName: final?.accountName ?? null,
      attempts,
      clips,
      credits: failure || running ? 0 : shape.credits,
      durationMs: running
        ? Math.round(now - at)
        : failure === 'no_account'
          ? Math.round(2 + rnd() * 6)
          : Math.round(
              failure && failure !== 'generation_failed'
                ? attempts.reduce((n, a) => n + a.durationMs, 0)
                : seconds * 1000
            ),
      clientIp: ips[Math.floor(rnd() * ips.length)],
      userAgent: AGENTS[Math.floor(rnd() * AGENTS.length)],
    })
  }
  return logs.sort((a, b) => b.at.localeCompare(a.at))
}

export function mockUsageLogs(filters: UsageFilters): UsageLog[] {
  store ??= build(Date.now())
  const since = Date.now() - RANGE_MS[filters.range]
  const q = filters.q.trim().toLowerCase()
  const rows = store.filter(
    (l) =>
      Date.parse(l.at) >= since &&
      (filters.status === 'all' || l.status === filters.status) &&
      (filters.operation === 'all' || l.operation === filters.operation) &&
      (filters.model === 'all' || l.model === filters.model) &&
      (filters.keyId === 'all' || l.keyId === filters.keyId) &&
      (filters.accountId === 'all' ||
        l.attempts.some((a) => a.accountId === filters.accountId)) &&
      (!filters.failoverOnly || l.attempts.length > 1) &&
      (!q ||
        [
          l.id,
          l.taskId ?? '',
          l.clientIp,
          l.errorMessage ?? '',
          ...l.clips.map((c) => c.id),
        ].some((s) => s.toLowerCase().includes(q)))
  )
  return rows
}

/** The filter choices: what the log holds. */
export function mockUsageFacets() {
  store ??= build(Date.now())
  const byId = <T extends { id: string; name: string }>(list: T[]) =>
    [...new Map(list.map((x) => [x.id, x])).values()].sort((a, b) =>
      a.name.localeCompare(b.name)
    )
  return {
    models: [...new Set(store.map((l) => l.model))].sort(),
    keys: byId(store.map((l) => ({ id: l.keyId, name: l.keyName }))),
    accounts: byId(
      store.flatMap((l) =>
        l.attempts.map((a) => ({ id: a.accountId, name: a.accountName }))
      )
    ),
  }
}
