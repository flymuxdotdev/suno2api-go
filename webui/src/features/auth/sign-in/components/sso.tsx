import { msg } from '@/i18n/msg'
import { AlertCircle, KeyRound } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { authPrimaryButtonClassName } from '../../lib/auth-styles'

/** Where GET /api/auth/oidc/start sends the browser: a full page load. */
function ssoStartUrl(redirect: string) {
  return `/api/auth/oidc/start?redirect=${encodeURIComponent(redirect)}`
}

type SsoButtonProps = {
  label: string
  redirect: string
  /** The only way in: the filled primary style. */
  primary: boolean
}

export function SsoButton({ label, redirect, primary }: SsoButtonProps) {
  const { t } = useTranslation()
  return (
    <Button
      asChild
      variant={primary ? 'default' : 'outline'}
      className={cn(
        authPrimaryButtonClassName,
        !primary && 'bg-background shadow-none'
      )}
    >
      <a href={ssoStartUrl(redirect)}>
        <KeyRound />
        {t('Sign in with {{name}}', { name: label })}
      </a>
    </Button>
  )
}

// The callback's ?sso_error= codes. Unknown ones get the generic text.
const SSO_ERRORS: Record<string, string> = {
  sso_disabled: msg('Single sign-on is turned off.'),
  sso_state_invalid: msg(
    'The sign-in took too long or was opened in another browser. Please try again.'
  ),
  sso_denied: msg('The sign-in was cancelled at the provider.'),
  sso_email_unverified: msg(
    'The provider did not confirm your email address, so no account could be matched.'
  ),
  sso_domain_not_allowed: msg(
    'Your email domain may not sign in here. Ask an administrator.'
  ),
  sso_no_account: msg(
    'There is no account for your email address. Ask an administrator to create one.'
  ),
  account_disabled: msg('This account has been disabled.'),
  rate_limited: msg('Too many attempts. Please wait a moment and try again.'),
  sso_failed: msg('Single sign-on failed. Please try again.'),
}

export function SsoError({ code }: { code: string }) {
  const { t } = useTranslation()
  return (
    <Alert variant='destructive'>
      <AlertCircle />
      <AlertDescription>
        {t(SSO_ERRORS[code] ?? SSO_ERRORS.sso_failed)}
      </AlertDescription>
    </Alert>
  )
}
