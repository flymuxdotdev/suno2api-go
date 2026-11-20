import { type AdminUser } from '@/client/types.gen'
import { msg } from '@/i18n/msg'
import { TONES } from '@/lib/tones'

export type UserStatus = AdminUser['status']

/** Default page size of GET /api/admin/users (the backend's default too). */
export const DEFAULT_PAGE_SIZE = 20

// Labels are i18n keys; translate them with t() where rendered.
export const statuses: { label: string; value: UserStatus }[] = [
  { label: msg('Active'), value: 'active' },
  { label: msg('Disabled'), value: 'disabled' },
]

export const statusBadgeClass: Record<UserStatus, string> = {
  active: TONES.success,
  disabled: TONES.muted,
}
