import { isAxiosError } from 'axios'
import i18n from '@/i18n/config'
import { msg } from '@/i18n/msg'

/** The backend's error body: `{code, message, details?}` (ErrorBody). */
type ApiError = {
  status?: number
  code: string
  message: string
  details?: unknown
}

/**
 * User-facing text per backend error code. Codes not listed here fall back to
 * the server's (English) message.
 */
const MESSAGES: Record<string, string> = {
  unauthorized: msg('You are not signed in, or your session has expired.'),
  forbidden: msg("You don't have permission to do that."),
  not_found: msg('The requested item was not found.'),
  rate_limited: msg('Too many attempts. Please wait a moment and try again.'),
  csrf_failed: msg('The request was rejected. Please reload the page.'),
  invalid_credentials: msg('Incorrect email or password.'),
  account_disabled: msg('This account has been disabled.'),
  email_not_verified: msg('Please verify your email address first.'),
  login_expired: msg('Your sign-in has expired. Please sign in again.'),
  totp_invalid: msg('The authentication code is incorrect.'),
  totp_setup_expired: msg('Two-factor setup has expired. Please start again.'),
  totp_already_enabled: msg('Two-factor authentication is already enabled.'),
  invalid_token: msg('This link is invalid or has expired.'),
  invalid_password: msg('The password is incorrect.'),
  registration_closed: msg('Registration is currently closed.'),
  email_taken: msg('This email address is already registered.'),
  insufficient_privilege: msg(
    "You can't grant permissions or roles that you don't have yourself."
  ),
  unknown_role: msg('One of the selected roles no longer exists.'),
  unknown_permission: msg('One of the selected permissions does not exist.'),
  role_code_taken: msg('A role with this code already exists.'),
  role_immutable: msg('This role cannot be modified.'),
  role_builtin: msg('Built-in roles cannot be deleted.'),
  role_in_use: msg('This role is still assigned to users.'),
  cannot_disable_self: msg("You can't disable your own account."),
  last_superadmin: msg('At least one active super administrator must remain.'),
}

function isErrorBody(data: unknown): data is Omit<ApiError, 'status'> {
  return (
    typeof data === 'object' &&
    data !== null &&
    typeof (data as { code?: unknown }).code === 'string' &&
    typeof (data as { message?: unknown }).message === 'string'
  )
}

/** The backend error carried by an axios error, or null for anything else. */
export function getApiError(error: unknown): ApiError | null {
  if (!isAxiosError(error)) return null
  const data: unknown = error.response?.data
  if (!isErrorBody(data)) return null
  return { ...data, status: error.response?.status }
}

/** True when `error` is a backend error with the given code. */
export function hasErrorCode(error: unknown, code: string): boolean {
  return getApiError(error)?.code === code
}

/** HTTP 401 with code `unauthorized`: the session is missing or expired. */
export function isUnauthorized(error: unknown): boolean {
  const apiError = getApiError(error)
  return apiError?.status === 401 && apiError.code === 'unauthorized'
}

function missingPermissions(details: unknown): string[] {
  const missing = (details as { missing?: unknown } | null)?.missing
  return Array.isArray(missing)
    ? missing.filter((m): m is string => typeof m === 'string')
    : []
}

/**
 * The translated message for a bare error code, e.g. one a batch stopped on.
 *
 * @public No caller yet.
 */
export function codeMessage(code: string): string {
  const key = MESSAGES[code]
  return key ? i18n.t(key) : code
}

/** Translated, user-facing message for any error thrown by the API client. */
export function apiErrorMessage(error: unknown): string {
  const apiError = getApiError(error)
  if (!apiError) {
    if (isAxiosError(error) && !error.response) {
      return i18n.t('Network error. Please check your connection.')
    }
    return i18n.t('Something went wrong!')
  }

  if (apiError.code === 'validation_error' && Array.isArray(apiError.details)) {
    const first: unknown = apiError.details[0]
    const detail = (first as { msg?: unknown } | undefined)?.msg
    if (typeof detail === 'string' && detail) return detail
  }

  const key = MESSAGES[apiError.code]
  if (!key) return apiError.message || i18n.t('Something went wrong!')

  const text = i18n.t(key)
  const missing = missingPermissions(apiError.details)
  return missing.length
    ? i18n.t('{{message}} Missing: {{permissions}}', {
        message: text,
        permissions: missing.join(', '),
      })
    : text
}
