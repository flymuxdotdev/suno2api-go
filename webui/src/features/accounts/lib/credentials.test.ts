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
  it.each(['', '  ', 'k ey', 'k\ney', 'k\tey'])(
    'rejects blank keys and internal whitespace in %j',
    (apiKey) => {
      expect(
        draftToCredentials('v0', {
          ...EMPTY_DRAFT,
          baseUrl: 'https://upstream.example.com',
          apiKey,
        })
      ).toBeNull()
    }
  )

  it('validates baseUrl and apiKey for v0 upstreams', () => {
    expect(draftToCredentials('v0', EMPTY_DRAFT)).toBeNull()
    expect(
      draftToCredentials('v0', {
        ...EMPTY_DRAFT,
        baseUrl: 'ftp://upstream.example.com',
        apiKey: 'sk-1',
      })
    ).toBeNull()
    expect(
      draftToCredentials('v0', {
        ...EMPTY_DRAFT,
        baseUrl: 'https://upstream.example.com/v0',
        apiKey: 'sk-1',
      })
    ).toEqual({
      type: 'v0',
      baseUrl: 'https://upstream.example.com',
      apiKey: 'sk-1',
    })
    expect(
      draftToCredentials('v0', {
        ...EMPTY_DRAFT,
        baseUrl: 'https://upstream.example.com/proxy/v0/',
        apiKey: 'sk-1',
      })
    ).toEqual({
      type: 'v0',
      baseUrl: 'https://upstream.example.com/proxy',
      apiKey: 'sk-1',
    })
    expect(
      draftToCredentials('v0', {
        ...EMPTY_DRAFT,
        baseUrl: ' https://upstream.example.com/// ',
        apiKey: '  sk-test-123 \r\n',
      })
    ).toEqual({
      type: 'v0',
      baseUrl: 'https://upstream.example.com',
      apiKey: 'sk-test-123',
    })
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
