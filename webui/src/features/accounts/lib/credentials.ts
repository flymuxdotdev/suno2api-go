import type {
  AccountAuthType,
  AccountCredentials,
  McpAuthFlow,
} from '../data/types'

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

/**
 * Pulls the client id and refresh token out of an MCP token file (the JSON
 * the OAuth flow saves: client_id, refresh_token, access_token, scope…).
 */
export function parseMcpTokenFile(
  text: string
): { clientId: string; refreshToken: string } | null {
  try {
    const data = JSON.parse(text) as Record<string, unknown>
    const clientId = data.client_id ?? data.clientId
    const token = data.refresh_token ?? data.refreshToken
    return typeof clientId === 'string' && typeof token === 'string'
      ? { clientId, refreshToken: token }
      : null
  } catch {
    return null
  }
}

/**
 * Reads what was pasted back after authorizing on Suno: the whole callback
 * URL (…/callback?code=…&state=…) or just the code. A URL whose state is
 * not the one this flow sent is refused, as is one carrying an error.
 */
export function parseAuthCallback(
  text: string,
  expectedState: string
): { code: string } | { error: 'state' | 'denied' | 'missing' } | null {
  const input = text.trim()
  if (!input) return null
  if (!/^https?:\/\//i.test(input)) return { code: input }
  let url: URL
  try {
    url = new URL(input)
  } catch {
    return { error: 'missing' }
  }
  if (url.searchParams.get('error')) return { error: 'denied' }
  const code = url.searchParams.get('code')
  if (!code) return { error: 'missing' }
  const state = url.searchParams.get('state')
  if (state !== null && state !== expectedState) return { error: 'state' }
  return { code }
}

/** The credential inputs of the add and re-import forms. */
export type CredentialDraft = {
  refreshToken: string
  sessionId: string
  clientId: string
  /** MCP: authorize on Suno (the usual way) or paste tokens by hand. */
  mcpMode: 'authorize' | 'manual'
  /** MCP: the authorization the server started, once the link exists. */
  flow: McpAuthFlow | null
  /** MCP: the callback URL or code pasted back. */
  callback: string
}

export const EMPTY_DRAFT: CredentialDraft = {
  refreshToken: '',
  sessionId: '',
  clientId: '',
  mcpMode: 'authorize',
  flow: null,
  callback: '',
}

/** The draft as credentials of `type`, or null while incomplete. */
export function draftToCredentials(
  type: AccountAuthType,
  draft: CredentialDraft
): AccountCredentials | null {
  const refreshToken = draft.refreshToken.trim()
  if (type === 'oauth') {
    const sessionId = draft.sessionId.trim()
    return refreshToken && sessionId ? { type, refreshToken, sessionId } : null
  }
  if (draft.mcpMode === 'manual') {
    const clientId = draft.clientId.trim()
    return refreshToken && clientId
      ? { type, grant: { clientId, refreshToken } }
      : null
  }
  if (!draft.flow) return null
  const parsed = parseAuthCallback(draft.callback, draft.flow.state)
  return parsed && 'code' in parsed
    ? { type, grant: { flowId: draft.flow.flowId, code: parsed.code } }
    : null
}
