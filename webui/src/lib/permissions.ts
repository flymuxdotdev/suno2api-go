/** Permission codes defined by the backend (see GET /api/admin/permissions). */
export const PERMISSIONS = [
  'user:read',
  'user:create',
  'user:update',
  'role:read',
  'role:create',
  'role:update',
  'role:delete',
  'setting:read',
  'setting:update',
  'account:read',
  'api_key:read',
  'group:read',
  'proxy:read',
  'usage:read',
] as const

export type Permission = (typeof PERMISSIONS)[number]
