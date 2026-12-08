import { describe, expect, it } from 'vitest'
import { parseProxyLines } from './parse'

describe('parseProxyLines', () => {
  it('reads one URL per line, with or without credentials', () => {
    const { proxies, invalid, duplicates } = parseProxyLines(
      'socks5://u:p%40ss@1.2.3.4:1080\n\nhttp://5.6.7.8:3128\n',
      []
    )
    expect(invalid).toBe(0)
    expect(duplicates).toBe(0)
    expect(
      proxies.map((p) => [p.protocol, p.host, p.port, p.username, p.password])
    ).toEqual([
      ['socks5', '1.2.3.4', 1080, 'u', 'p@ss'],
      ['http', '5.6.7.8', 3128, '', ''],
    ])
  })

  it('counts bad lines and duplicates', () => {
    const existing = [
      { protocol: 'http', host: '5.6.7.8', port: 3128, username: null },
    ]
    const result = parseProxyLines(
      [
        'http://5.6.7.8:3128',
        'ftp://1.1.1.1:21',
        'not a url',
        'http://9.9.9.9',
        'socks5://2.2.2.2:1080',
        'socks5://2.2.2.2:1080',
      ].join('\n'),
      existing
    )
    expect(result.proxies).toHaveLength(1)
    expect(result.invalid).toBe(3)
    expect(result.duplicates).toBe(2)
  })

  it('does not crash on unescaped percent characters in credentials', () => {
    const { proxies, invalid, duplicates } = parseProxyLines(
      'socks5://u%1:p%ZZ@1.2.3.4:1080',
      []
    )
    expect(invalid).toBe(0)
    expect(duplicates).toBe(0)
    expect(proxies).toHaveLength(1)
    expect(proxies[0].username).toBe('u%1')
    expect(proxies[0].password).toBe('p%ZZ')
    expect(proxies[0].upstreamProxyId).toBeNull()
  })

  it('applies an optional upstream proxy to every parsed entry', () => {
    const { proxies } = parseProxyLines(
      'socks5://1.2.3.4:1080\nhttp://5.6.7.8:3128',
      [],
      'upstream-1'
    )
    expect(proxies.map((p) => p.upstreamProxyId)).toEqual([
      'upstream-1',
      'upstream-1',
    ])
  })
})
