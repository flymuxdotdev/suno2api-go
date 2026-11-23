import { describe, expect, it } from 'vitest'
import {
  EMPTY_DRAFT,
  draftToCredentials,
  parseCredentialExport,
} from './credentials'

describe('draftToCredentials', () => {
  it('needs a refresh token for OAuth and allows optional session id', () => {
    expect(draftToCredentials('oauth', EMPTY_DRAFT)).toBeNull()
    expect(
      draftToCredentials('oauth', { ...EMPTY_DRAFT, refreshToken: ' tok ' })
    ).toEqual({ type: 'oauth', refreshToken: 'tok', sessionId: '' })
    expect(
      draftToCredentials('oauth', {
        ...EMPTY_DRAFT,
        refreshToken: ' tok ',
        sessionId: 'sess_1',
      })
    ).toEqual({ type: 'oauth', refreshToken: 'tok', sessionId: 'sess_1' })
  })
})

describe('pasted JSON', () => {
  it('reads the cookie exporter for OAuth', () => {
    expect(
      parseCredentialExport('{"refreshToken":"tok","sessionId":"sess_1"}')
    ).toEqual({ refreshToken: 'tok', sessionId: 'sess_1' })
    expect(parseCredentialExport('{"__client":"tok"}')).toEqual({
      refreshToken: 'tok',
      sessionId: '',
    })
    expect(parseCredentialExport('a bare cookie')).toBeNull()
  })
})
