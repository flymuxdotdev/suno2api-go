import { isAxiosError } from 'axios'
import i18n from '@/i18n/config'
import { msg } from '@/i18n/msg'

/**
 * The backend's error body: `{code, message, details?}`, where details is a
 * flat string map (internal/server/encoding.go).
 */
type ApiError = {
  status?: number
  code: string
  message: string
  details?: Record<string, string>
}

/**
 * User-facing text per backend error code. Codes not listed here fall back to
 * the server's (English) message.
 */
const MESSAGES: Record<string, string> = {
  unauthorized: msg('You are not signed in, or your session has expired.'),
  forbidden: msg("You don't have permission to do that."),
  not_found: msg('The requested item was not found.'),
  validation_error: msg('Please check the entered values and try again.'),
  bad_request: msg('The request was invalid. Please check it and try again.'),
  method_not_allowed: msg('This action is not supported.'),
  conflict: msg(
    'The item was changed by someone else. Reload it and try again.'
  ),
  payload_too_large: msg('The upload is too large.'),
  client_closed_request: msg('The request was cancelled.'),
  service_unavailable: msg(
    'The service is temporarily unavailable. Please try again later.'
  ),
  timeout: msg('The server took too long to respond. Please try again.'),
  internal_error: msg('Something went wrong on the server. Please try again.'),
  rate_limited: msg('Too many attempts. Please wait a moment and try again.'),
  csrf_failed: msg('The request was rejected. Please reload the page.'),
  invalid_credentials: msg('Incorrect email or password.'),
  account_disabled: msg('This account has been disabled.'),
  email_not_verified: msg('Please verify your email address first.'),
  invalid_token: msg('This link is invalid or has expired.'),
  invalid_password: msg('The password is incorrect.'),
  registration_closed: msg('Registration is currently closed.'),
  email_taken: msg('This email address is already registered.'),
  password_login_disabled: msg(
    'Password sign-in is turned off. Use single sign-on.'
  ),
  oidc_discovery_failed: msg(
    "The provider's discovery document could not be fetched, or it names a different issuer."
  ),
  oidc_incomplete: msg(
    'To turn on single sign-on, fill in the issuer URL, client ID and client secret.'
  ),
  sso_disabled: msg('Single sign-on is turned off.'),
  sso_state_invalid: msg(
    'The sign-in took too long or was opened in another browser. Please try again.'
  ),
  sso_denied: msg('The sign-in was cancelled at the provider.'),
  sso_failed: msg('Single sign-on failed. Please try again.'),
  sso_email_unverified: msg(
    'The provider did not confirm your email address, so no account could be matched.'
  ),
  sso_domain_not_allowed: msg(
    'Your email domain may not sign in here. Ask an administrator.'
  ),
  sso_no_account: msg(
    'There is no account for your email address. Ask an administrator to create one.'
  ),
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
  self_update_disabled: msg(
    'In-place self-update is disabled for this deployment.'
  ),
  update_in_progress: msg('A system update is already in progress.'),
  no_update_available: msg('Already running the latest version.'),
  update_failed: msg(
    'The system update failed. Check server logs for details.'
  ),
  suno_account_not_found: msg('This Suno account no longer exists.'),
  suno_token_refresh_failed: msg(
    'Could not refresh the Suno token. Re-import the account credentials if the token was revoked.'
  ),
  suno_upstream_failed: msg(
    'Suno returned an error while checking this account. Please try again.'
  ),
  suno_invalid_credentials: msg(
    'The Suno credentials were rejected. Check the refresh token and session ID.'
  ),
  suno_unsupported_auth_type: msg(
    'This authentication type is not supported yet.'
  ),
  suno_group_not_found: msg('This group no longer exists.'),
  suno_group_name_taken: msg('A group with this name already exists.'),
  suno_proxy_not_found: msg('This proxy no longer exists.'),
  suno_proxy_invalid: msg('The proxy address or protocol is invalid.'),
  suno_proxy_capacity_exceeded: msg(
    'This proxy has reached its maximum number of bound accounts.'
  ),
  suno_proxy_chain_cycle: msg(
    'A proxy cannot reference itself in a proxy chain.'
  ),
  suno_proxy_chain_too_deep: msg(
    'Nested proxies only support up to 2 hops (one upstream proxy).'
  ),
  suno_api_key_not_found: msg('This API key no longer exists.'),
  clip_not_found: msg('This audio clip media is no longer available.'),
  ace_account_not_found: msg('This ACE Music account no longer exists.'),
  ace_token_refresh_failed: msg(
    'Could not refresh the ACE Music session. Re-import the ace_rt cookie if it expired.'
  ),
  ace_upstream_failed: msg(
    'ACE Music returned an error while checking this account. Please try again.'
  ),
  ace_invalid_credentials: msg(
    'The ACE Music credentials were rejected. Check the ace_rt cookie value.'
  ),
  ace_task_not_found: msg('This ACE Music task was not found.'),
  ace_clip_not_found: msg('This ACE Music clip was not found.'),
  ace_upload_not_found: msg('This ACE Music upload was not found.'),
  ace_plan_required: msg(
    'This operation requires a paid ACE Music plan on the owning account.'
  ),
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

/** `details.missing`: comma-separated permission codes. */
function missingPermissions(details: ApiError['details']): string[] {
  const missing = details?.missing
  return typeof missing === 'string' && missing
    ? missing.split(',').map((m) => m.trim())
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

  const key = MESSAGES[apiError.code]
  if (!key) return apiError.message || i18n.t('Something went wrong!')

  const text = i18n.t(key)
  // A validation error's message names the field and the rule
  // ("name: 1 to 64 characters"); show it after the translated prefix.
  if (apiError.code === 'validation_error' && apiError.message) {
    return i18n.t('{{message}} Details: {{detail}}', {
      message: text,
      detail: apiError.message,
    })
  }
  const missing = missingPermissions(apiError.details)
  return missing.length
    ? i18n.t('{{message}} Missing: {{permissions}}', {
        message: text,
        permissions: missing.join(', '),
      })
    : text
}
