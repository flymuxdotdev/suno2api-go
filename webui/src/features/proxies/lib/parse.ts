import type { ProxyInput, ProxyProtocol } from '../data/types'

const PROTOCOLS: ProxyProtocol[] = ['http', 'https', 'socks5', 'socks5h']

type ParsedProxies = {
  proxies: ProxyInput[]
  invalid: number
  /** Already in the list, or repeated in the paste. */
  duplicates: number
}

function safeDecode(value: string): string {
  try {
    return decodeURIComponent(value)
  } catch {
    return value
  }
}

/**
 * Reads the quick-add list: one proxy URL per line,
 * protocol://[user:pass@]host:port. Each becomes a proxy named after its
 * host, with the given defaults for the rest.
 */
export function parseProxyLines(
  text: string,
  existing: {
    protocol: string
    host: string
    port: number
    username: string | null
  }[],
  upstreamProxyId: string | null = null
): ParsedProxies {
  const seen = new Set(
    existing.map(
      (p) => `${p.protocol}://${p.username ?? ''}@${p.host}:${p.port}`
    )
  )
  const proxies: ProxyInput[] = []
  let invalid = 0
  let duplicates = 0
  for (const raw of text.split('\n')) {
    const line = raw.trim()
    if (!line) continue
    let url: URL
    try {
      url = new URL(line)
    } catch {
      invalid++
      continue
    }
    const protocol = url.protocol.replace(':', '') as ProxyProtocol
    const port = Number(url.port)
    if (!PROTOCOLS.includes(protocol) || !url.hostname || !port) {
      invalid++
      continue
    }
    const username = safeDecode(url.username)
    const key = `${protocol}://${username}@${url.hostname}:${port}`
    if (seen.has(key)) {
      duplicates++
      continue
    }
    seen.add(key)
    proxies.push({
      name: url.hostname,
      protocol,
      host: url.hostname,
      port,
      username,
      password: safeDecode(url.password),
      maxAccounts: null,
      expiresAt: null,
      fallback: 'none',
      backupProxyId: null,
      upstreamProxyId,
      note: '',
    })
  }
  return { proxies, invalid, duplicates }
}
