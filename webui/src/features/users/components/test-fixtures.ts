import { type AdminUserOut, type RoleOut } from '@/client/types.gen'

export function makeRole(overrides: Partial<RoleOut> = {}): RoleOut {
  return {
    id: 'role-editor',
    code: 'editor',
    name: 'Editors',
    description: '',
    isBuiltin: false,
    isSuper: false,
    permissions: ['user:read'],
    userCount: 0,
    createdAt: '2026-01-01T00:00:00Z',
    updatedAt: '2026-01-01T00:00:00Z',
    ...overrides,
  }
}

export function makeUser(overrides: Partial<AdminUserOut> = {}): AdminUserOut {
  return {
    id: 'user-1',
    email: 'alice@example.com',
    displayName: 'Alice',
    status: 'active',
    emailVerified: true,
    totpEnabled: false,
    lastLoginAt: null,
    createdAt: '2026-01-01T00:00:00Z',
    updatedAt: '2026-01-01T00:00:00Z',
    roles: [],
    ...overrides,
  }
}
