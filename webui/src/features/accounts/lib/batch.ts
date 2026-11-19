import type { AccountCredentials } from '../data/types'

const str = (v: unknown) =>
  typeof v === 'string' && v.trim() ? v.trim() : null

/** One record as OAuth or MCP credentials; null when it is neither. */
function toCredentials(record: unknown): AccountCredentials | null {
  if (!record || typeof record !== 'object') return null
  const r = record as Record<string, unknown>
  const clientId = str(r.client_id ?? r.clientId)
  const sessionId = str(r.sessionId ?? r.session_id)
  const refreshToken = str(r.refresh_token ?? r.refreshToken ?? r.__client)
  if (!refreshToken) return null
  // An MCP token file names its OAuth client; a web session has a session.
  if (clientId) return { type: 'mcp', grant: { clientId, refreshToken } }
  if (sessionId) return { type: 'oauth', refreshToken, sessionId }
  return null
}

type BatchParse = {
  accounts: AccountCredentials[]
  /** Records (or lines) that are neither OAuth nor MCP credentials. */
  invalid: number
}

/**
 * Reads a batch of accounts: a JSON array, or one JSON object per line.
 * Each object is the cookie exporter's (refreshToken + sessionId: OAuth)
 * or an MCP token file (client_id + refresh_token: MCP).
 */
export function parseBatch(text: string): BatchParse {
  const input = text.trim()
  if (!input) return { accounts: [], invalid: 0 }

  let records: unknown[]
  if (input.startsWith('[')) {
    try {
      const parsed: unknown = JSON.parse(input)
      records = Array.isArray(parsed) ? parsed : [parsed]
    } catch {
      return { accounts: [], invalid: 1 }
    }
  } else {
    records = input
      .split('\n')
      .map((line) => line.trim())
      .filter(Boolean)
      .map((line) => {
        try {
          return JSON.parse(line) as unknown
        } catch {
          return null
        }
      })
  }

  const accounts: AccountCredentials[] = []
  let invalid = 0
  for (const record of records) {
    const credentials = toCredentials(record)
    if (credentials) accounts.push(credentials)
    else invalid++
  }
  return { accounts, invalid }
}
