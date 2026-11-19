import { describe, expect, it } from 'vitest'
import {
  EMPTY_DRAFT,
  draftToCredentials,
  parseAuthCallback,
  parseCredentialExport,
  parseMcpTokenFile,
} from './credentials'

describe('draftToCredentials', () => {
  it('needs a token and session id for OAuth', () => {
    const draft = { ...EMPTY_DRAFT, refreshToken: ' tok ', sessionId: '' }
    expect(draftToCredentials('oauth', draft)).toBeNull()
    expect(
      draftToCredentials('oauth', { ...draft, sessionId: 'sess_1' })
    ).toEqual({ type: 'oauth', refreshToken: 'tok', sessionId: 'sess_1' })
  })

  it('needs a token and client id for MCP tokens pasted by hand', () => {
    const draft = {
      ...EMPTY_DRAFT,
      mcpMode: 'manual' as const,
      refreshToken: 'tok',
    }
    expect(draftToCredentials('mcp', draft)).toBeNull()
    expect(draftToCredentials('mcp', { ...draft, clientId: 'c_1' })).toEqual({
      type: 'mcp',
      grant: { clientId: 'c_1', refreshToken: 'tok' },
    })
  })

  it('needs a started flow and its code for MCP authorization', () => {
    const flow = { flowId: 'f_1', authUrl: 'https://x', state: 's_1' }
    const draft = { ...EMPTY_DRAFT, callback: 'abc' }
    expect(draftToCredentials('mcp', draft)).toBeNull()
    expect(draftToCredentials('mcp', { ...draft, flow })).toEqual({
      type: 'mcp',
      grant: { flowId: 'f_1', code: 'abc' },
    })
  })
})

describe('parseAuthCallback', () => {
  const cb = 'http://localhost:8941/callback'

  it('takes the code from the URL or a bare code', () => {
    expect(parseAuthCallback(`${cb}?code=abc&state=s_1`, 's_1')).toEqual({
      code: 'abc',
    })
    expect(parseAuthCallback('  abc  ', 's_1')).toEqual({ code: 'abc' })
    expect(parseAuthCallback('', 's_1')).toBeNull()
  })

  it('refuses another flow, a denial or a URL without a code', () => {
    expect(parseAuthCallback(`${cb}?code=abc&state=other`, 's_1')).toEqual({
      error: 'state',
    })
    expect(parseAuthCallback(`${cb}?error=access_denied`, 's_1')).toEqual({
      error: 'denied',
    })
    expect(parseAuthCallback(cb, 's_1')).toEqual({ error: 'missing' })
  })
})

describe('pasted JSON', () => {
  it('reads the cookie exporter for OAuth', () => {
    expect(
      parseCredentialExport('{"refreshToken":"tok","sessionId":"sess_1"}')
    ).toEqual({ refreshToken: 'tok', sessionId: 'sess_1' })
    expect(parseCredentialExport('a bare cookie')).toBeNull()
  })

  it('reads the MCP token file', () => {
    const file = JSON.stringify({
      access_token: 'a',
      expires_in: 900,
      refresh_token: 'r',
      client_id: 'c',
    })
    expect(parseMcpTokenFile(file)).toEqual({
      clientId: 'c',
      refreshToken: 'r',
    })
    expect(parseMcpTokenFile('{"refresh_token":"r"}')).toBeNull()
  })
})
