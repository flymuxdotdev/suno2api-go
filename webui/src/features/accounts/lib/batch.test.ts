import { describe, expect, it } from 'vitest'
import { parseBatch } from './batch'

const oauth = { refreshToken: 'r1', sessionId: 's1' }
const mcp = { client_id: 'c1', refresh_token: 'r2', access_token: 'a' }

describe('parseBatch', () => {
  it('reads one object per line and tells the types apart', () => {
    const text = `${JSON.stringify(oauth)}\n\n${JSON.stringify(mcp)}\n`
    expect(parseBatch(text)).toEqual({
      accounts: [
        { type: 'oauth', refreshToken: 'r1', sessionId: 's1' },
        { type: 'mcp', grant: { clientId: 'c1', refreshToken: 'r2' } },
      ],
      invalid: 0,
    })
  })

  it('reads a JSON array', () => {
    expect(parseBatch(JSON.stringify([oauth, mcp])).accounts).toHaveLength(2)
  })

  it('counts lines that are not credentials', () => {
    const text = [
      JSON.stringify(oauth),
      'not json',
      JSON.stringify({ refreshToken: 'only a token' }),
    ].join('\n')
    expect(parseBatch(text)).toMatchObject({ invalid: 2 })
    expect(parseBatch('[broken').invalid).toBe(1)
    expect(parseBatch('   ')).toEqual({ accounts: [], invalid: 0 })
  })
})
