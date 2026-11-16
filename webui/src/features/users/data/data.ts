import { type AdminUserOut } from '@/client/types.gen'
import { msg } from '@/i18n/msg'

export type UserStatus = AdminUserOut['status']

/** Default page size of GET /api/admin/users (the backend's default too). */
export const DEFAULT_PAGE_SIZE = 20

// Labels are i18n keys; translate them with t() where rendered.
export const statuses: { label: string; value: UserStatus }[] = [
  { label: msg('Active'), value: 'active' },
  { label: msg('Disabled'), value: 'disabled' },
]

export const statusBadgeClass: Record<UserStatus, string> = {
  active: 'bg-teal-100/30 text-teal-900 dark:text-teal-200 border-teal-200',
  disabled:
    'bg-destructive/10 dark:bg-destructive/50 text-destructive dark:text-primary border-destructive/10',
}
