import { useState } from 'react'
import { useForm, useWatch } from 'react-hook-form'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  getAuthConfigQueryKey,
  getSystemSettingsQueryKey,
  listRolesOptions,
  testOidcSettingsMutation,
  updateOidcSettingsMutation,
} from '@/client/@tanstack/react-query.gen'
import type {
  OidcSettings,
  OidcSettingsWritable,
  OidcTestResult,
} from '@/client/types.gen'
import { CheckCircle2, Copy, Loader2, PlugZap } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { copyText } from '@/lib/clipboard'
import { useCan } from '@/lib/session'
import { Button } from '@/components/ui/button'
import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { PasswordInput } from '@/components/password-input'
import {
  SettingsForm,
  SettingsGroup,
  SwitchField,
  TextField,
} from './settings-form'

/** Radix Select needs a non-empty value for "the built-in user role". */
const DEFAULT_ROLE = 'default'

type OidcValues = {
  enabled: boolean
  buttonLabel: string
  issuer: string
  clientId: string
  /** A new secret; empty keeps the stored one. */
  clientSecret: string
  /** Space- or comma-separated. */
  scopes: string
  autoCreateUsers: boolean
  defaultRoleId: string
  allowedEmailDomains: string
  passwordLoginDisabled: boolean
  requireVerifiedEmail: boolean
}

const splitList = (s: string) =>
  s
    .split(/[\s,]+/)
    .map((v) => v.trim())
    .filter(Boolean)

function toValues(s: OidcSettings): OidcValues {
  return {
    enabled: s.enabled,
    buttonLabel: s.buttonLabel,
    issuer: s.issuer,
    clientId: s.clientId,
    clientSecret: '',
    scopes: s.scopes.join(' '),
    autoCreateUsers: s.autoCreateUsers,
    defaultRoleId: s.defaultRoleId || DEFAULT_ROLE,
    allowedEmailDomains: s.allowedEmailDomains.join(', '),
    passwordLoginDisabled: s.passwordLoginDisabled,
    requireVerifiedEmail: !s.allowUnverifiedEmail,
  }
}

function toBody(v: OidcValues): OidcSettingsWritable {
  return {
    enabled: v.enabled,
    buttonLabel: v.buttonLabel.trim(),
    issuer: v.issuer.trim(),
    clientId: v.clientId.trim(),
    clientSecret: v.clientSecret,
    scopes: splitList(v.scopes),
    autoCreateUsers: v.autoCreateUsers,
    defaultRoleId: v.defaultRoleId === DEFAULT_ROLE ? '' : v.defaultRoleId,
    allowedEmailDomains: splitList(v.allowedEmailDomains),
    // Single sign-on only makes no sense with single sign-on off.
    passwordLoginDisabled: v.enabled && v.passwordLoginDisabled,
    // Unverified emails are only allowed when auto-creating new accounts.
    allowUnverifiedEmail: v.autoCreateUsers && !v.requireVerifiedEmail,
  }
}

type OidcSettingsFormProps = {
  settings: OidcSettings
  readOnly: boolean
}

/**
 * The one OpenID Connect provider (Casdoor, Keycloak, Authentik, Okta, …)
 * people can sign in with. The client secret is write-only: the form only
 * learns whether one is stored.
 */
export function OidcSettingsForm({
  settings,
  readOnly,
}: OidcSettingsFormProps) {
  const { t } = useTranslation()
  const can = useCan()
  const queryClient = useQueryClient()
  const form = useForm<OidcValues>({ values: toValues(settings) })
  const [tested, setTested] = useState<OidcTestResult | null>(null)

  const [enabled, autoCreate, issuer, buttonLabel] = useWatch({
    control: form.control,
    name: ['enabled', 'autoCreateUsers', 'issuer', 'buttonLabel'],
  })
  const roles = useQuery({
    ...listRolesOptions(),
    enabled: can('role:read'),
  })
  const grantable = (roles.data?.roles ?? []).filter((r) => !r.isSuper)

  const save = useMutation({
    ...updateOidcSettingsMutation(),
    onSuccess: async () => {
      await Promise.all([
        queryClient.invalidateQueries({
          queryKey: getSystemSettingsQueryKey(),
        }),
        queryClient.invalidateQueries({ queryKey: getAuthConfigQueryKey() }),
      ])
      toast.success(t('Settings saved'))
    },
  })
  const test = useMutation({
    ...testOidcSettingsMutation(),
    onMutate: () => setTested(null),
    onSuccess: (result) => setTested(result),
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
        name='enabled'
        label={t('Enable single sign-on')}
        description={t(
          'Shows a sign-in button for your OpenID Connect provider on the sign-in page.'
        )}
      />

      <SettingsGroup title={t('Provider')}>
        <TextField
          control={form.control}
          name='issuer'
          label={t('Issuer URL')}
          placeholder='https://sso.example.com'
          mono
          full
          hint={t(
            'Its /.well-known/openid-configuration must name the same issuer. For Casdoor, the address of its backend.'
          )}
          addon={
            !readOnly && (
              <Button
                type='button'
                variant='outline'
                disabled={test.isPending || !issuer.trim()}
                onClick={() => test.mutate({ body: toBody(form.getValues()) })}
              >
                {test.isPending ? (
                  <Loader2 className='animate-spin' />
                ) : (
                  <PlugZap />
                )}
                {t('Test connection')}
              </Button>
            )
          }
        />
        {tested && (
          <div
            data-settings-span='full'
            className='space-y-1 rounded-lg border border-emerald-500/30 bg-emerald-500/10 p-3 text-xs'
          >
            <p className='flex items-center gap-1.5 font-medium text-emerald-700 dark:text-emerald-400'>
              <CheckCircle2 className='size-4' />
              {t('The provider answered.')}
            </p>
            <dl className='grid grid-cols-[auto_1fr] gap-x-3 gap-y-0.5 font-mono break-all text-muted-foreground'>
              <dt>{t('Authorization endpoint')}</dt>
              <dd>{tested.authorizationEndpoint}</dd>
              <dt>{t('Token endpoint')}</dt>
              <dd>{tested.tokenEndpoint}</dd>
            </dl>
          </div>
        )}
        <TextField
          control={form.control}
          name='clientId'
          label={t('Client ID')}
          mono
        />
        <FormField
          control={form.control}
          name='clientSecret'
          render={({ field }) => (
            <FormItem className='min-w-0'>
              <FormLabel>{t('Client secret')}</FormLabel>
              <FormControl>
                <PasswordInput
                  {...field}
                  autoComplete='new-password'
                  placeholder={
                    settings.clientSecretSet
                      ? t('Saved. Leave empty to keep it.')
                      : undefined
                  }
                />
              </FormControl>
              <FormDescription>
                {t('Stored encrypted and never shown again.')}
              </FormDescription>
            </FormItem>
          )}
        />
        <TextField
          control={form.control}
          name='buttonLabel'
          label={t('Provider name')}
          placeholder='SSO'
          hint={t('The button reads “Sign in with {{name}}”.', {
            name: buttonLabel.trim() || 'SSO',
          })}
        />
        <TextField
          control={form.control}
          name='scopes'
          label={t('Scopes')}
          placeholder='profile email'
          mono
          hint={t('openid is always requested. Empty: profile email.')}
        />
        <FormItem className='min-w-0' data-settings-span='full'>
          <FormLabel htmlFor='oidc-redirect-url'>{t('Redirect URI')}</FormLabel>
          <div className='flex gap-2'>
            <Input
              id='oidc-redirect-url'
              readOnly
              value={settings.redirectUrl}
              className='font-mono text-xs md:text-xs'
            />
            <Button
              type='button'
              variant='outline'
              size='icon'
              aria-label={t('Copy redirect URI')}
              onClick={() => void copyText(settings.redirectUrl)}
            >
              <Copy />
            </Button>
          </div>
          <FormDescription>
            {t(
              'Register this as the callback (redirect) URL of the application at the provider.'
            )}
          </FormDescription>
        </FormItem>
      </SettingsGroup>

      <SettingsGroup title={t('Accounts')}>
        <SwitchField
          control={form.control}
          name='autoCreateUsers'
          label={t('Create accounts on first sign-in')}
          description={t(
            'Off: only people who already have an account (same verified email) can sign in with the provider.'
          )}
        />
        <FormField
          control={form.control}
          name='defaultRoleId'
          render={({ field }) => (
            <FormItem className='min-w-0'>
              <FormLabel>{t('Role for new accounts')}</FormLabel>
              <Select
                value={field.value}
                onValueChange={field.onChange}
                disabled={!autoCreate || readOnly || !can('role:read')}
              >
                <FormControl>
                  <SelectTrigger className='w-full'>
                    <SelectValue />
                  </SelectTrigger>
                </FormControl>
                <SelectContent>
                  <SelectItem value={DEFAULT_ROLE}>
                    {t('Default (user)')}
                  </SelectItem>
                  {grantable
                    .filter((r) => r.code !== 'user')
                    .map((r) => (
                      <SelectItem key={r.id} value={r.id}>
                        {r.name}
                      </SelectItem>
                    ))}
                  {/* A saved role this list cannot show (no role:read). */}
                  {field.value !== DEFAULT_ROLE &&
                    !grantable.some((r) => r.id === field.value) && (
                      <SelectItem value={field.value}>
                        {t('Saved role')}
                      </SelectItem>
                    )}
                </SelectContent>
              </Select>
            </FormItem>
          )}
        />
        <TextField
          control={form.control}
          name='allowedEmailDomains'
          label={t('Allowed email domains')}
          placeholder='example.com, example.org'
          mono
          hint={t(
            'Only these domains may link or create an account. Empty: any.'
          )}
        />
        <SwitchField
          control={form.control}
          name='requireVerifiedEmail'
          label={t('Require verified email')}
          forcedOn={!autoCreate}
          description={t(
            "Only sign in people whose email the provider reports as verified. When off, a first sign-in without a verified email gets a new account under a placeholder address; it never links to or takes an existing email. Turn off only if the provider controls its users' email addresses: the allowed domains are then checked against an unverified address."
          )}
        />
      </SettingsGroup>

      <SwitchField
        control={form.control}
        name='passwordLoginDisabled'
        label={t('Single sign-on only')}
        disabled={!enabled}
        description={t(
          'Hides the password form and sign-up. Should the provider be down, super administrators can still sign in with a password at /sign-in?password=1.'
        )}
      />
    </SettingsForm>
  )
}
