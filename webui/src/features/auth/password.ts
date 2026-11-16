import { z } from 'zod'
import i18n from '@/i18n/config'

/** The backend's password rule (8–128 characters); messages resolve lazily. */
export const passwordSchema = () =>
  z
    .string()
    .min(1, { error: () => i18n.t('Please enter your password.') })
    .min(8, {
      error: () => i18n.t('Password must be at least 8 characters long.'),
    })
    .max(128, {
      error: () => i18n.t('Password must not be longer than 128 characters.'),
    })
