/**
 * An upstream Suno account as the accounts page shows it, shaped like the
 * response the backend will serve. Until that endpoint exists, `mock.ts`
 * produces it. Fields follow suno2api3's accounts table plus the live
 * billing info Suno returns from /api/billing/info/.
 */

/** Set by an operator (active/disabled) or the system (error). */
export type AccountStatus = 'active' | 'disabled' | 'error'

/** `paid` is a subscription the gateway does not know by name yet. */
export type AccountTier = 'free' | 'pro' | 'premier' | 'platinum' | 'paid'

/**
 * How the gateway reaches Suno for this account:
 * - oauth: the suno.com web session (Clerk __client cookie + session id),
 *   calling the web Studio API.
 * - v0: an upstream /v0-compatible API Key gateway (e.g. HUM Music Cloud).
 */
export type AccountAuthType = 'oauth' | 'v0'

/** Credentials pasted in to add an account or replace its tokens. */
export type AccountCredentials =
  | {
      type: 'oauth'
      refreshToken: string
      sessionId: string
    }
  | {
      type: 'v0'
      baseUrl: string
      apiKey: string
    }

/** Live billing info, cached by the backend for a few minutes. */
export type AccountBilling = {
  /** Song credits left to spend now (Suno's total_credits_left). */
  credits: number
  monthlyUsage: number
  monthlyLimit: number
  /** Credits for visuals (videos, covers), separate from song credits. */
  visualCredits: number
  /** Song downloads left this period. */
  downloadsRemaining: number
  /** Null on the free plan, which does not bill. */
  billingPeriod: 'month' | 'year' | null
  nextBillingAt: string | null
  isPastDue: boolean
  /** Free plans earn credits back on a timer. */
  replenish: { credits: number; intervalSecs: number } | null
  fetchedAt: string
}

/** A Suno model this account may use (from its billing info). */
export type AccountModel = {
  /** Public alias clients send, e.g. suno-v5. */
  name: string
  /** Suno's internal model id, e.g. chirp-crow. */
  mv: string
  /** Display name, e.g. "Suno v5". */
  label: string
  description: string
  isDefault: boolean
}

/** The fields the edit dialog can change. */
export type AccountPatch = {
  name: string
  note: string
  priority: number
  weight: number
  /** Optional maximum concurrent generation tasks (0 = unlimited); omit to preserve current cap. */
  maxConcurrency?: number
  /** A group id, or null for none. */
  groupId: string | null
  /** A managed proxy id, or null for direct. */
  proxyId: string | null
  /** User-managed model whitelist; empty clears restrictions (all models). */
  models: AccountModel[]
  /** Account-level model mapping rules (requested model or prefix* -> actual upstream model). */
  modelMapping: Record<string, string>
  /** Optional manual plan tier override ("free" | "pro" | "premier" | "platinum" | "paid"). */
  tier?: string
  /** Optional updated base URL for v0 API Key accounts. */
  baseUrl?: string
  /** Optional rotated API key for v0 API Key accounts (empty keeps existing key). */
  apiKey?: string
}

export type SunoAccount = {
  id: string
  /** The operator's label; Suno's Clerk session has no email. */
  name: string
  note: string
  authType: AccountAuthType
  /** Normalized http(s) base URL for v0 accounts; empty for oauth accounts. */
  baseUrl: string
  status: AccountStatus
  /** Why the account is in error, e.g. the refresh token was revoked. */
  statusMessage: string | null
  /** Resting after a rate limit or captcha challenge, until then. */
  cooldownUntil: string | null
  cooldownReason: string | null
  tier: AccountTier
  /** Null until the first billing fetch succeeds. */
  billing: AccountBilling | null
  billingError: string | null
  /** Lower goes first; weight shares the work within one priority. */
  priority: number
  weight: number
  /** Maximum concurrent generation tasks (0 = unlimited). */
  maxConcurrency: number
  /** Live count of in-flight generation tasks holding a slot on this account. */
  activeTasks: number
  /** Live count of assigned/affinity tasks waiting for a free slot on this account. */
  waitingTasks: number
  group: { id: string; name: string } | null
  /** Null means a direct connection. `display` has no credentials. */
  proxy: { id: string; name: string; display: string } | null
  tokenExpiresAt: string
  lastUsedAt: string | null
  createdAt: string
  successCount: number
  failureCount: number
  /** Token refreshes that failed since the last success. */
  refreshFailureCount: number
  /** The manual order (lower first), changed by dragging cards. */
  position: number
  /**
   * Success rate per 10-minute bucket, oldest first, over the last 20
   * buckets; null where the account was not used.
   */
  health: (number | null)[]
  /** User-managed model whitelist. Empty means unrestricted (all models). */
  models: AccountModel[]
  /** Account-level model mapping rules (requested model or prefix* -> actual upstream model). */
  modelMapping: Record<string, string>
  todayTasks: number
  /** Tasks finished in the last 60 seconds. */
  rpm: number
}

/** The accounts list reply with live pool-level unassigned queue depth. */
export type AccountPool = {
  accounts: SunoAccount[]
  poolWaitingTasks: number
  groupWaitingTasks: Record<string, number>
}
