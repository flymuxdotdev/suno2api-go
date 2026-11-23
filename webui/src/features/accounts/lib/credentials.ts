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
}

export const EMPTY_DRAFT: CredentialDraft = {
  refreshToken: '',
  sessionId: '',
}

/** The draft as OAuth credentials, or null while incomplete. */
export function draftToCredentials(
  type: AccountAuthType,
  draft: CredentialDraft
): AccountCredentials | null {
  const refreshToken = draft.refreshToken.trim()
  const sessionId = draft.sessionId.trim()
  return refreshToken ? { type, refreshToken, sessionId } : null
}
