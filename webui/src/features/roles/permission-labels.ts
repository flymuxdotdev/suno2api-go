import type { Permission } from '@/client/types.gen'
import { msg } from '@/i18n/msg'
import { type TFunction } from 'i18next'

// Permission codes are translated by code. A code the frontend does not know
// yet (added in the backend later) falls back to the backend description.
const PERMISSION_LABELS: Record<string, string> = {
  'user:read': msg('View users'),
  'user:create': msg('Create users'),
  'user:update': msg('Edit users, assign roles and disable accounts'),
  'role:read': msg('View roles and permissions'),
  'role:create': msg('Create roles'),
  'role:update': msg('Edit roles and their permissions'),
  'role:delete': msg('Delete roles'),
  'setting:read': msg('View system settings'),
  'setting:update': msg('Change system settings'),
  'system:update': msg('Apply binary updates and restart the server'),
  'account:read': msg('View upstream Suno accounts'),
  'account:create': msg('Import and add upstream Suno accounts'),
  'account:update': msg('Edit and manage upstream Suno accounts'),
  'account:delete': msg('Delete upstream Suno accounts'),
  'api_key:read': msg('View client API keys'),
  'api_key:create': msg('Create client API keys'),
  'api_key:update': msg('Edit and rotate client API keys'),
  'api_key:delete': msg('Delete client API keys'),
  'group:read': msg('View groups'),
  'group:create': msg('Create groups'),
  'group:update': msg('Edit groups'),
  'group:delete': msg('Delete groups'),
  'proxy:read': msg('View outbound proxies'),
  'proxy:create': msg('Add outbound proxies'),
  'proxy:update': msg('Edit and test outbound proxies'),
  'proxy:delete': msg('Delete outbound proxies'),
  'usage:read': msg('View usage logs'),
}

const GROUP_LABELS: Record<string, string> = {
  user: msg('User management'),
  role: msg('Role management'),
  setting: msg('System configuration'),
  account: msg('Account management'),
  api_key: msg('API key management'),
  group: msg('Group management'),
  proxy: msg('Proxy management'),
  usage: msg('Usage logs'),
}

export function permissionLabel(t: TFunction, permission: Permission) {
  const key = PERMISSION_LABELS[permission.code]
  return key ? t(key) : permission.description || permission.code
}

export function groupLabel(t: TFunction, group: string) {
  const key = GROUP_LABELS[group]
  return key ? t(key) : group
}

export type PermissionGroup = {
  group: string
  permissions: Permission[]
}

/** Groups permissions by `group`, keeping the backend's order. */
export function groupPermissions(permissions: Permission[]): PermissionGroup[] {
  const groups = new Map<string, Permission[]>()
  for (const permission of permissions) {
    const list = groups.get(permission.group) ?? []
    list.push(permission)
    groups.set(permission.group, list)
  }
  return [...groups].map(([group, list]) => ({ group, permissions: list }))
}
