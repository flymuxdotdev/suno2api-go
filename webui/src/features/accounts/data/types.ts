/**
 * An upstream Suno account as the accounts page shows it, shaped like the
 * response the backend will serve. Until that endpoint exists, `mock.ts`
 * produces it. Fields follow suno2api3's accounts table plus the live
 * billing info Suno returns from /api/billing/info/.
 */

/** Set by an operator (active/disabled) or the system (error). */
export type AccountStatus = 'active' | 'disabled' | 'error'

export type AccountTier = 'free' | 'pro' | 'premier'

/** Live billing info, cached by the backend for a few minutes. */
export type AccountBilling = {
  /** Credits left to spend now (Suno's total_credits_left). */
  credits: number
  monthlyUsage: number
  monthlyLimit: number
  isPastDue: boolean
  /** Free plans earn credits back on a timer. */
  replenish: { credits: number; intervalSecs: number } | null
  fetchedAt: string
}

export type SunoAccount = {
  id: string
  /** The operator's label; Suno's Clerk session has no email. */
  name: string
  note: string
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
  /** Higher goes first; weight shares the work within one priority. */
  priority: number
  weight: number
  group: { id: string; name: string } | null
  /** Null means a direct connection. `display` has no credentials. */
  proxy: { id: string; name: string; display: string } | null
  tokenExpiresAt: string
  lastUsedAt: string | null
  createdAt: string
  successCount: number
  failureCount: number
  /**
   * Success rate per 10-minute bucket, oldest first, over the last 20
   * buckets; null where the account was not used.
   */
  health: (number | null)[]
  todayTasks: number
  /** Tasks finished in the last 60 seconds. */
  rpm: number
}
