import type { ProxyProtocol } from './types'

/*
 * The mock's proxies, shared with the accounts mock so both pages agree on
 * which proxies exist. No imports here, so either mock may use it.
 */

type ProxySeed = {
  id: string
  name: string
  protocol: ProxyProtocol
  host: string
  port: number
  username: string | null
}

export const PROXY_SEEDS: ProxySeed[] = [
  {
    id: 'p_1',
    name: 'US West 01',
    protocol: 'socks5',
    host: '203.0.113.21',
    port: 1080,
    username: 'suno01',
  },
  {
    id: 'p_2',
    name: 'US West 02',
    protocol: 'socks5',
    host: '203.0.113.22',
    port: 1080,
    username: 'suno02',
  },
  {
    id: 'p_3',
    name: 'JP Tokyo 01',
    protocol: 'http',
    host: '198.51.100.10',
    port: 3128,
    username: null,
  },
  {
    id: 'p_4',
    name: 'SG 01',
    protocol: 'http',
    host: '198.51.100.40',
    port: 8080,
    username: null,
  },
  {
    id: 'p_5',
    name: 'US East 01',
    protocol: 'socks5h',
    host: '192.0.2.7',
    port: 1080,
    username: 'east',
  },
  {
    id: 'p_6',
    name: 'DE Frankfurt 01',
    protocol: 'https',
    host: '192.0.2.12',
    port: 443,
    username: 'fra',
  },
  {
    id: 'p_7',
    name: 'UK London 01',
    protocol: 'socks5',
    host: '192.0.2.3',
    port: 1080,
    username: null,
  },
  {
    id: 'p_8',
    name: 'HK 01',
    protocol: 'http',
    host: '198.51.100.88',
    port: 8888,
    username: 'hk',
  },
  {
    id: 'p_9',
    name: 'US West spare',
    protocol: 'socks5',
    host: '203.0.113.30',
    port: 1080,
    username: 'spare',
  },
  {
    id: 'p_10',
    name: 'Trial pool',
    protocol: 'http',
    host: '198.51.100.200',
    port: 3128,
    username: null,
  },
]

/** protocol://host:port, without credentials. */
export function proxyAddress(p: Pick<ProxySeed, 'protocol' | 'host' | 'port'>) {
  return `${p.protocol}://${p.host}:${p.port}`
}
