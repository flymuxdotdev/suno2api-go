import { useForm } from 'react-hook-form'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import {
  getAuthConfigQueryKey,
  getSystemSettingsQueryKey,
  updateAuthSettingsMutation,
} from '@/client/@tanstack/react-query.gen'
import type { AuthSettings } from '@/client/types.gen'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import {
  SettingsForm,
  SettingsGroup,
  SwitchField,
  TextField,
} from './settings-form'

type AuthFormValues = {
  registrationEnabled: boolean
  emailVerificationRequired: boolean
  publicBaseUrl: string
  sessionTtlSeconds: string
  emailVerifyTtlSeconds: string
  passwordResetTtlSeconds: string
  enableDocs: boolean
}

function toValues(s: AuthSettings): AuthFormValues {
  return {
    registrationEnabled: s.registrationEnabled ?? true,
    emailVerificationRequired: s.emailVerificationRequired ?? true,
    publicBaseUrl: s.publicBaseUrl || 'http://localhost:5173',
    sessionTtlSeconds: String(s.sessionTtlSeconds || 604800),
    emailVerifyTtlSeconds: String(s.emailVerifyTtlSeconds || 86400),
    passwordResetTtlSeconds: String(s.passwordResetTtlSeconds || 3600),
    enableDocs: s.enableDocs ?? false,
  }
}

function parseIntOr(v: string, fallback: number): number {
  const n = Number.parseInt(v, 10)
  return Number.isFinite(n) ? n : fallback
}

function toBody(v: AuthFormValues): AuthSettings {
  return {
    registrationEnabled: v.registrationEnabled,
    emailVerificationRequired: v.emailVerificationRequired,
    publicBaseUrl: v.publicBaseUrl.trim(),
    sessionTtlSeconds: parseIntOr(v.sessionTtlSeconds, 604800),
    emailVerifyTtlSeconds: parseIntOr(v.emailVerifyTtlSeconds, 86400),
    passwordResetTtlSeconds: parseIntOr(v.passwordResetTtlSeconds, 3600),
    enableDocs: v.enableDocs,
  }
}

type AuthSettingsFormProps = {
  settings: AuthSettings
  /** Without `setting:update` the fields are shown but disabled. */
  readOnly: boolean
}

export function AuthSettingsForm({
  settings,
  readOnly,
}: AuthSettingsFormProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const form = useForm<AuthFormValues>({ values: toValues(settings) })

  // No onError: the global handler toasts the translated error.
  const save = useMutation({
    ...updateAuthSettingsMutation(),
    onSuccess: async () => {
      await Promise.all([
        queryClient.invalidateQueries({
          queryKey: getSystemSettingsQueryKey(),
        }),
        // The public flags read by the sign-in and sign-up pages.
        queryClient.invalidateQueries({ queryKey: getAuthConfigQueryKey() }),
      ])
      toast.success(t('Settings saved'))
    },
  })

  return (
    <SettingsForm
      form={form}
      onSubmit={(values) => save.mutate({ body: toBody(values) })}
      readOnly={readOnly}
      saving={save.isPending}
    >
      <SwitchField
        control={form.control}
        name='registrationEnabled'
        label={t('Allow registration')}
        description={t(
          'Visitors can create their own accounts on the sign-up page.'
        )}
      />
      <SwitchField
        control={form.control}
        name='emailVerificationRequired'
        label={t('Require email verification')}
        description={t(
          'New accounts must confirm their email address before they can sign in.'
        )}
      />
      <SwitchField
        control={form.control}
        name='enableDocs'
        label={t('Enable API docs (/swagger)')}
        description={t(
          'Serve the authenticated Swagger UI at /swagger for administrators with setting:read.'
        )}
      />

      <SettingsGroup title={t('Site & token lifetimes')}>
        <TextField
          control={form.control}
          name='publicBaseUrl'
          label={t('Public base URL')}
          placeholder='https://suno.example.com'
          mono
          full
          hint={t(
            'Origin used to build email verification links, password reset links, and the OIDC callback URL.'
          )}
        />
        <TextField
          control={form.control}
          name='sessionTtlSeconds'
          label={t('Session lifetime (seconds)')}
          placeholder='604800'
          mono
          hint={t('Between 300 and 2592000 seconds (default 604800 = 7 days).')}
        />
        <TextField
          control={form.control}
          name='emailVerifyTtlSeconds'
          label={t('Email verification TTL (seconds)')}
          placeholder='86400'
          mono
          hint={t('Between 300 and 604800 seconds (default 86400 = 24 hours).')}
        />
        <TextField
          control={form.control}
          name='passwordResetTtlSeconds'
          label={t('Password reset TTL (seconds)')}
          placeholder='3600'
          mono
          hint={t('Between 300 and 86400 seconds (default 3600 = 1 hour).')}
        />
      </SettingsGroup>
    </SettingsForm>
  )
}
