/**
 * An upstream Suno account as the accounts page shows it, shaped like the
 * response the backend will serve. Until that endpoint exists, `mock.ts`
 * produces it. Fields follow suno2api3's accounts table plus the live
 * billing info Suno returns from /api/billing/info/.
 */

/** Set by an operator (active/disabled) or the system (error). */
export type AccountStatus = 'active' | 'disabled' | 'error'

export type AccountTier = 'free' | 'pro' | 'premier'

/**
 * How the gateway reaches Suno for this account; an account is one or the
 * other, and the two take different request paths.
 * - oauth: the suno.com web session (Clerk __client cookie + session id),
 *   calling the web API.
 * - mcp: Suno's official OAuth 2.1 grant (needs MCP access from Suno),
 *   calling api.suno.com/mcp and /v0.
 */
export type AccountAuthType = 'oauth' | 'mcp'

/** Credentials pasted in to add an account or replace its tokens. */
export type AccountCredentials =
  | { type: 'oauth'; refreshToken: string; sessionId: string }
  | { type: 'mcp'; grant: McpGrantInput }

/**
 * An MCP grant: the code from an authorization the server started (the
 * usual way), or a client id and refresh token obtained elsewhere.
 */
export type McpGrantInput =
  | { flowId: string; code: string }
  | { clientId: string; refreshToken: string }

/**
 * An MCP authorization the server started: the link to open, and the
 * state the callback must carry back.
 */
export type McpAuthFlow = {
  flowId: string
  authUrl: string
  state: string
}

/** What an MCP grant holds besides the (hidden) tokens. */
export type McpGrant = {
  clientId: string
  scopes: string[]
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
  /** A group id, or null for none. */
  groupId: string | null
  /** A managed proxy id, or null for direct. */
  proxyId: string | null
}

export type SunoAccount = {
  id: string
  /** The operator's label; Suno's Clerk session has no email. */
  name: string
  note: string
  authType: AccountAuthType
  /** Set for MCP accounts only. */
  mcp: McpGrant | null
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
  /** Token refreshes that failed since the last success. */
  refreshFailureCount: number
  /** The manual order (lower first), changed by dragging cards. */
  position: number
  /**
   * Success rate per 10-minute bucket, oldest first, over the last 20
   * buckets; null where the account was not used.
   */
  health: (number | null)[]
  /** Empty until the first billing fetch. */
  models: AccountModel[]
  todayTasks: number
  /** Tasks finished in the last 60 seconds. */
  rpm: number
}
