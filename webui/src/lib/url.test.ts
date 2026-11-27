import { describe, expect, it } from 'vitest'
import { isHttpUrl } from './url'

describe('isHttpUrl', () => {
  it('accepts http and https URLs', () => {
    expect(isHttpUrl('https://idp.example.com/authorize?state=1')).toBe(true)
    expect(isHttpUrl('http://localhost:8080/auth')).toBe(true)
    expect(isHttpUrl('HTTPS://suno.com/song/abc')).toBe(true)
  })

  it('rejects non-http schemes and malformed URLs', () => {
    expect(isHttpUrl('javascript:alert(1)')).toBe(false)
    expect(isHttpUrl('JAVASCRIPT:alert(1)')).toBe(false)
    expect(isHttpUrl('data:text/html,<script>alert(1)</script>')).toBe(false)
    expect(isHttpUrl('vbscript:msgbox(1)')).toBe(false)
    expect(isHttpUrl('file:///etc/passwd')).toBe(false)
    expect(isHttpUrl('http:example.com')).toBe(false)
    expect(isHttpUrl('/relative/path')).toBe(false)
    expect(isHttpUrl('//evil.example/path')).toBe(false)
    expect(isHttpUrl('')).toBe(false)
  })
})
