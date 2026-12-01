import type { SunoOperation } from '@/lib/suno'

/**
 * One call to the gateway as the backend's usage log keeps it: the
 * attempts it made, Suno's operation, the songs and the upstream credits
 * the pool spent (recorded for the operator, never charged to a client).
 * `mock.ts` builds them for tests.
 */

/** A long generation stays running until its last clip completes. */
export type UsageStatus = 'success' | 'failed' | 'running'

/**
 * Why a call or one attempt failed. Upstream faults (rate limits, captcha,
 * credits, auth, Suno errors, the network) move the call to another
 * account; the client's own errors (bad request, rejected content) never
 * do. Keys have no quota: the gateway charges no client.
 */
export type UsageErrorType =
  | 'rate_limited'
  | 'captcha'
  | 'out_of_credits'
  | 'auth_failed'
  | 'upstream_error'
  | 'network'
  | 'bad_request'
  | 'content_rejected'
  | 'generation_failed'
  | 'no_account'

/** One try against one upstream account. */
export type UsageAttempt = {
  /** 1-based. */
  n: number
  accountId: string
  accountName: string
  outcome: 'success' | UsageErrorType
  /** Null: no answer (network error). */
  httpStatus: number | null
  durationMs: number
  /** What Suno or the network said, trimmed. */
  error: string | null
}

export type UsageClip = {
  id: string
  title: string
  /** Null until the clip is done. */
  durationSec: number | null
  status:
    | 'complete'
    | 'streaming'
    | 'submitted'
    | 'queued'
    | 'error'
    | 'unknown'
  errorStage?: string | null
  errorMessage?: string | null
}

export type UsageRequestParams = {
  title: string
  description: string
  style: string
  negativeStyle: string
  lyrics: string
  instrumental: boolean | null
  vocalGender: string
  weirdness: number | null
  styleInfluence: number | null
  audioInfluence: number | null
  variety: number | null
  duration: number | null
  voiceId: string
  maxMode: boolean | null
}

export type UsageLog = {
  /** Request ID, also sent to the client in X-Request-Id. */
  id: string
  /** The gateway's task, for long generations; null for instant calls. */
  taskId: string | null
  at: string
  keyId: string
  keyName: string
  operation: SunoOperation
  /** Effective target model after global/account mapping, e.g. v6-mini. */
  model: string
  /** Original model requested by the client before mapping, when provided. */
  requestedModel?: string
  /** The route the client called. */
  endpoint: string
  status: UsageStatus
  errorType: UsageErrorType | null
  errorMessage: string | null
  /** The account that served it (the last attempt); null if none was tried. */
  accountId: string | null
  accountName: string | null
  attempts: UsageAttempt[]
  clips: UsageClip[]
  requestParams?: UsageRequestParams | null
  /** Suno credits spent; 0 for failed calls and free operations. */
  credits: number
  /** Submit to the last clip done (or to the answer for instant calls). */
  durationMs: number
  clientIp: string
  userAgent: string
}

export type UsageRange = '1h' | '24h' | '7d' | '30d'

export type UsageFilters = {
  range: UsageRange
  /** Request or task ID, clip ID, IP or error text. */
  q: string
  status: UsageStatus | 'all'
  operation: SunoOperation | 'all'
  model: string
  keyId: string
  accountId: string
  /** Only calls that moved to another account. */
  failoverOnly: boolean
}
