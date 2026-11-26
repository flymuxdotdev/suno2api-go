import { describe, expect, it } from 'vitest'
import { parseBatch } from './batch'

const oauth = { refreshToken: 'r1', sessionId: 's1' }
const oauthBare = { __client: 'r2' }

describe('parseBatch', () => {
  it('reads one OAuth object per line', () => {
    const text = `${JSON.stringify(oauth)}\n\n${JSON.stringify(oauthBare)}\n`
    expect(parseBatch(text)).toEqual({
      accounts: [
        { type: 'oauth', refreshToken: 'r1', sessionId: 's1' },
        { type: 'oauth', refreshToken: 'r2', sessionId: '' },
      ],
      invalid: 0,
    })
  })

  it('reads a JSON array', () => {
    expect(
      parseBatch(JSON.stringify([oauth, oauthBare])).accounts
    ).toHaveLength(2)
  })

  it('counts lines that are not valid OAuth credentials', () => {
    const text = [
      JSON.stringify(oauth),
      'not json',
      JSON.stringify({ client_id: 'c1', refresh_token: 'r2' }),
    ].join('\n')
    expect(parseBatch(text)).toMatchObject({ invalid: 2 })
    expect(parseBatch('[broken').invalid).toBe(1)
    expect(parseBatch('   ')).toEqual({ accounts: [], invalid: 0 })
  })
})
