/**
 * An outbound proxy as the proxies page shows it, shaped like the response
 * the backend will serve (sub2api's central proxy list: accounts point at a
 * proxy by id). Passwords are never sent back; `hasAuth` says one is set.
 */

export type ProxyProtocol = 'http' | 'https' | 'socks5' | 'socks5h'

/** Set by an operator (active/disabled) or the system (expired). */
export type ProxyStatus = 'active' | 'disabled' | 'expired'

/** What happens to its accounts when the proxy expires. */
export type ProxyFallback = 'none' | 'backup' | 'direct'

/** The last check: connectivity, the exit IP, and whether Suno answers. */
export type ProxyCheck = {
  ok: boolean
  latencyMs: number | null
  exitIp: string | null
  /** Two-letter country code of the exit IP. */
  country: string | null
  city: string | null
  /** Suno through this proxy: fine, asks for captchas, or unreachable. */
  suno: 'ok' | 'captcha' | 'blocked' | null
  error: string | null
  checkedAt: string
}

export type Proxy = {
  id: string
  name: string
  protocol: ProxyProtocol
  host: string
  port: number
  /** Shown; the password is not. */
  username: string | null
  hasAuth: boolean
  status: ProxyStatus
  /** Null until the first check. */
  check: ProxyCheck | null
  /** Accounts bound to this proxy. */
  accountCount: number
  /** How many accounts may share its IP; null for no cap. */
  maxAccounts: number | null
  expiresAt: string | null
  fallback: ProxyFallback
  backupProxyId: string | null
  upstreamProxyId: string | null
  note: string
  createdAt: string
}

/** What the add and edit forms send. */
export type ProxyInput = {
  name: string
  protocol: ProxyProtocol
  host: string
  port: number
  username: string
  /** Empty on edit keeps the current password. */
  password: string
  maxAccounts: number | null
  expiresAt: string | null
  fallback: ProxyFallback
  backupProxyId: string | null
  upstreamProxyId: string | null
  note: string
}
