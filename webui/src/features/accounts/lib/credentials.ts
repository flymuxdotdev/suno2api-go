import type { AccountAuthType, AccountCredentials } from '../data/types'

/**
 * Pulls the refresh token and session id out of the JSON the Suno cookie
 * exporter produces, when that is what was pasted. Null for anything else
 * (e.g. a bare __client cookie), which is then used as the token as is.
 */
export function parseCredentialExport(
  text: string
): { refreshToken: string; sessionId: string } | null {
  try {
    const data = JSON.parse(text) as Record<string, unknown>
    const token = data.refreshToken ?? data.__client
    const session = data.sessionId ?? data.session_id
    return typeof token === 'string'
      ? {
          refreshToken: token,
          sessionId: typeof session === 'string' ? session : '',
        }
      : null
  } catch {
    return null
  }
}

/** The credential inputs of the add and re-import forms. */
export type CredentialDraft = {
  refreshToken: string
  sessionId: string
  baseUrl: string
  apiKey: string
}

export const EMPTY_DRAFT: CredentialDraft = {
  refreshToken: '',
  sessionId: '',
  baseUrl: '',
  apiKey: '',
}

/**
 * Normalizes a /v0 base URL, stripping trailing slashes and gently stripping a
 * single redundant trailing /v0 path segment. Returns null when invalid.
 */
export function normalizeV0BaseUrl(
  raw: string
): { normalized: string; strippedV0: boolean } | null {
  const trimmed = raw.trim()
  if (!trimmed) return null
  try {
    const u = new URL(trimmed)
    if (
      (u.protocol !== 'http:' && u.protocol !== 'https:') ||
      u.host.length === 0 ||
      u.username !== '' ||
      u.password !== '' ||
      u.search !== '' ||
      u.hash !== ''
    ) {
      return null
    }
    let cleanPath = u.pathname.replace(/\/+$/, '')
    let strippedV0 = false
    const lower = cleanPath.toLowerCase()
    if (lower === '/v0') {
      cleanPath = ''
      strippedV0 = true
    } else if (lower.endsWith('/v0')) {
      cleanPath = cleanPath.slice(0, -3).replace(/\/+$/, '')
      strippedV0 = true
    }
    const normalized = `${u.protocol}//${u.host}${cleanPath}`
    return { normalized, strippedV0 }
  } catch {
    return null
  }
}

/** Validates that raw is an http:// or https:// base URL (a trailing /v0 is gently normalized). */
export function isValidV0BaseUrl(raw: string): boolean {
  return normalizeV0BaseUrl(raw) !== null
}

/** The draft as OAuth or /v0 API Key credentials, or null while incomplete. */
export function draftToCredentials(
  type: AccountAuthType,
  draft: CredentialDraft
): AccountCredentials | null {
  if (type === 'v0') {
    const parsed = normalizeV0BaseUrl(draft.baseUrl)
    const apiKey = draft.apiKey.trim()
    if (!parsed || !apiKey || /\s/.test(apiKey)) {
      return null
    }
    return { type: 'v0', baseUrl: parsed.normalized, apiKey }
  }
  const refreshToken = draft.refreshToken.trim()
  const sessionId = draft.sessionId.trim()
  return refreshToken ? { type: 'oauth', refreshToken, sessionId } : null
}
