import type { Me } from '@/client/types.gen'
import { describe, expect, it } from 'vitest'
import { PERMISSIONS } from './permissions'
import { can, safeRedirect } from './session'

describe('safeRedirect', () => {
  it('accepts same-app relative paths', () => {
    expect(safeRedirect('/')).toBe('/')
    expect(safeRedirect('/accounts')).toBe('/accounts')
    expect(safeRedirect('/users?page=2#top')).toBe('/users?page=2#top')
    expect(safeRedirect('/swagger/index.html')).toBe('/swagger/index.html')
  })

  it('rejects protocol-relative, backslash, external and control-char paths', () => {
    expect(safeRedirect(undefined)).toBe('/')
    expect(safeRedirect('')).toBe('/')
    expect(safeRedirect('https://evil.example')).toBe('/')
    expect(safeRedirect('//evil.example/path')).toBe('/')
    expect(safeRedirect('/\\evil.example')).toBe('/')
    expect(safeRedirect('/accounts\\..\\admin')).toBe('/')
    expect(safeRedirect('/accounts\r\nSet-Cookie: a=b')).toBe('/')
    expect(safeRedirect('/accounts\x00')).toBe('/')
    expect(safeRedirect('/accounts\x7f')).toBe('/')
    expect(safeRedirect('/\t/evil.example')).toBe('/')
  })
})

describe('RBAC permissions', () => {
  it('includes all gateway resource CRUD permissions', () => {
    for (const resource of ['account', 'api_key', 'group', 'proxy']) {
      for (const action of ['read', 'create', 'update', 'delete']) {
        expect(PERMISSIONS).toContain(`${resource}:${action}`)
      }
    }
  })

  it('checks permissions accurately with can()', () => {
    const me = {
      isSuper: false,
      permissions: ['account:read', 'group:update'],
    } as Me
    expect(can(me, 'account:read')).toBe(true)
    expect(can(me, 'account:create')).toBe(false)
    expect(can(me, 'group:update')).toBe(true)
    expect(can(me, 'group:delete')).toBe(false)
  })
})
