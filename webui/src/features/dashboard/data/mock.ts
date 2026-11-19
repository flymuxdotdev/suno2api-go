import type {
  AccountPool,
  ClientKeyUsage,
  KeyRanking,
  DashboardRange,
  DashboardStats,
  ModelUsage,
  OperationUsage,
  SunoOperation,
  TrendPoint,
} from './types'

/*
 * Mock dashboard data until the backend serves real usage. Seeded, so a range
 * shows the same numbers on every render and reload; buckets end at the
 * current hour so the chart looks live. Remove with the switch to the API.
 */

const HOUR = 3_600_000
const DAY = 24 * HOUR

const MODELS: [model: string, share: number][] = [
  ['suno-v5.5-turbo', 0.34],
  ['suno-v5', 0.27],
  ['suno-v4.5-plus', 0.18],
  ['suno-v4.5-all', 0.1],
  ['suno-v4.5', 0.07],
  ['suno-v4', 0.04],
]

const OPERATIONS: [op: SunoOperation, share: number, failRate: number][] = [
  ['generate', 0.56, 0.05],
  ['extend', 0.12, 0.06],
  ['cover', 0.1, 0.08],
  ['lyrics', 0.09, 0.01],
  ['stems', 0.06, 0.04],
  ['export', 0.04, 0.02],
  ['remaster', 0.03, 0.09],
]

/** How many keys the dashboard shows by name. */
const TOP_KEYS = 8

// Weights, not shares: normalised below.
const KEYS: [id: string, name: string, weight: number][] = [
  ['k_01', 'Studio web', 30],
  ['k_02', 'Batch jobs', 21],
  ['k_03', 'Partner API', 14],
  ['k_04', 'Mobile app', 9],
  ['k_05', 'Discord bot', 7],
  ['k_06', 'Video editor plugin', 5],
  ['k_07', 'Staging', 3.5],
  ['k_08', 'Podcast intros', 2.5],
  ['k_09', 'Hackathon team', 2],
  ['k_10', 'QA smoke tests', 1.5],
  ['k_11', 'Demo site', 1.2],
  ['k_12', 'Jingle shop', 1],
  ['k_13', 'Load test', 0.8],
  ['k_14', 'Legacy client', 0.5],
]
const KEY_WEIGHT = KEYS.reduce((n, [, , w]) => n + w, 0)

// Pool totals; the per-account list belongs to the accounts page.
const POOL: AccountPool = {
  total: 128,
  active: 103,
  coolingDown: 9,
  unavailable: 16,
  creditsLeft: 412_800,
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

// Tasks per hour by local hour of day: quiet at night, busy in the evening.
function hourlyLoad(hour: number) {
  return (
    18 +
    30 * Math.max(0, Math.sin(((hour - 7) / 24) * 2 * Math.PI)) +
    (hour >= 19 && hour <= 23 ? 14 : 0)
  )
}

function split(total: number, share: number, rnd: () => number) {
  return Math.round(total * share * (0.9 + rnd() * 0.2))
}

const SEED: Record<DashboardRange, number> = { '24h': 24, '7d': 7, '30d': 30 }

export function mockDashboard(
  range: DashboardRange,
  now = new Date()
): DashboardStats {
  const rnd = random(SEED[range])
  const hourly = range === '24h'
  const buckets = hourly ? 24 : range === '7d' ? 7 : 30
  const step = hourly ? HOUR : DAY

  const end = new Date(now)
  if (hourly) end.setMinutes(0, 0, 0)
  else end.setHours(0, 0, 0, 0)

  const trend: TrendPoint[] = []
  for (let i = buckets - 1; i >= 0; i--) {
    const start = new Date(end.getTime() - i * step)
    const load = hourly
      ? hourlyLoad(start.getHours())
      : // a day of hourly load, growing a little over the month
        24 *
        34 *
        (1 + (buckets - i) / 120) *
        (start.getDay() % 6 === 0 ? 1.2 : 1)
    const tasks = Math.round(load * (0.85 + rnd() * 0.3))
    const failed = Math.round(tasks * (0.03 + rnd() * 0.05))
    trend.push({
      ts: start.toISOString(),
      succeeded: tasks - failed,
      failed,
      credits: Math.round((tasks - failed) * (9 + rnd() * 2)),
    })
  }

  const tasks = trend.reduce((n, p) => n + p.succeeded + p.failed, 0)
  const failed = trend.reduce((n, p) => n + p.failed, 0)
  const credits = trend.reduce((n, p) => n + p.credits, 0)

  const models: ModelUsage[] = MODELS.map(([model, share]) => {
    const t = split(tasks, share, rnd)
    const f = Math.round(t * (failed / tasks) * (0.7 + rnd() * 0.6))
    return {
      model,
      tasks: t,
      failed: f,
      songs: Math.round((t - f) * 1.9),
      credits: split(credits, share, rnd),
    }
  })

  const operations: OperationUsage[] = OPERATIONS.map(
    ([operation, share, failRate]) => {
      const t = split(tasks, share, rnd)
      return { operation, tasks: t, failed: Math.round(t * failRate) }
    }
  )

  const all: ClientKeyUsage[] = KEYS.map(([id, name, weight]) => {
    const share = weight / KEY_WEIGHT
    const t = split(tasks, share, rnd)
    const f = Math.round(t * (failed / tasks) * (0.4 + rnd() * 1.2))
    return {
      id,
      name,
      tasks: t,
      failed: f,
      songs: Math.round((t - f) * 1.9),
      credits: split(credits, share, rnd),
    }
  }).sort((a, b) => b.tasks - a.tasks)
  const rest = all.slice(TOP_KEYS)
  const keys: KeyRanking = {
    top: all.slice(0, TOP_KEYS),
    others: rest.length
      ? {
          count: rest.length,
          tasks: rest.reduce((n, k) => n + k.tasks, 0),
          failed: rest.reduce((n, k) => n + k.failed, 0),
          songs: rest.reduce((n, k) => n + k.songs, 0),
          credits: rest.reduce((n, k) => n + k.credits, 0),
        }
      : null,
  }

  const songs = Math.round((tasks - failed) * 1.9)
  return {
    range,
    summary: {
      tasks,
      failed,
      songs,
      songSeconds: Math.round(songs * (150 + rnd() * 30)),
      credits,
      p50Seconds: Math.round(48 + rnd() * 20),
      activeKeys: KEYS.length,
    },
    trend,
    models,
    operations,
    pool: POOL,
    keys,
  }
}
