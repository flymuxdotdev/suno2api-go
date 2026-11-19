/**
 * The dashboard's data, shaped like the response the backend will serve.
 * Until that endpoint exists, `mock.ts` produces it.
 */

export type DashboardRange = '24h' | '7d' | '30d'

/** One time bucket: an hour for 24h, a day otherwise. */
export type TrendPoint = {
  /** Bucket start, ISO 8601. */
  ts: string
  succeeded: number
  failed: number
  /** Suno credits spent by the tasks in this bucket. */
  credits: number
}

export type ModelUsage = {
  /** Public model alias, e.g. suno-v5. */
  model: string
  tasks: number
  failed: number
  /** Clips returned (a generate task usually yields two). */
  songs: number
  credits: number
}

/** A kind of Suno task: generate, extend, cover, stems… */
export type OperationUsage = {
  operation: SunoOperation
  tasks: number
  failed: number
}

export type SunoOperation =
  | 'generate'
  | 'extend'
  | 'cover'
  | 'remaster'
  | 'stems'
  | 'lyrics'
  | 'export'

/**
 * Upstream Suno account pool totals. The accounts themselves are listed on
 * their own page, since a pool can hold far too many to show here.
 */
export type AccountPool = {
  total: number
  /** Schedulable now. */
  active: number
  /** Resting after a rate limit or captcha challenge. */
  coolingDown: number
  /** Disabled, past due, out of credits or signed out. */
  unavailable: number
  /** Credits left across the schedulable accounts. */
  creditsLeft: number
}

type KeyTotals = {
  tasks: number
  failed: number
  songs: number
  credits: number
}

export type ClientKeyUsage = KeyTotals & {
  id: string
  name: string
}

/**
 * The busiest client keys, and the rest summed: there can be any number of
 * keys, so the backend never sends them all.
 */
export type KeyRanking = {
  /** The busiest keys (the backend picks how many, about 8), busiest first. */
  top: ClientKeyUsage[]
  /** Every other key that called in the range; null when there are none. */
  others: (KeyTotals & { count: number }) | null
}

export type DashboardStats = {
  range: DashboardRange
  summary: {
    tasks: number
    failed: number
    songs: number
    /** Total length of the songs, in seconds. */
    songSeconds: number
    credits: number
    /** Median time from submit to the last clip completing, in seconds. */
    p50Seconds: number
    activeKeys: number
  }
  trend: TrendPoint[]
  models: ModelUsage[]
  operations: OperationUsage[]
  pool: AccountPool
  keys: KeyRanking
}
