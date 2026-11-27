import { useState } from 'react'
import { useForm, useWatch } from 'react-hook-form'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import {
  getSystemSettingsQueryKey,
  testMailSettingsMutation,
  updateMailSettingsMutation,
} from '@/client/@tanstack/react-query.gen'
import type {
  MailSettings,
  MailSettingsWritable,
  MailTestResult,
} from '@/client/types.gen'
import { AlertCircle, CheckCircle2, Loader2, Send } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { useMe } from '@/lib/session'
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

type MailValues = {
  enabled: boolean
  from: string
  smtpHost: string
  smtpPort: string
  smtpUsername: string
  /** A new SMTP password; empty keeps the stored one. */
  smtpPassword: string
  smtpSecurity: 'starttls' | 'tls' | 'none'
  smtpInsecureSkipVerify: boolean
  timeoutSeconds: string
}

function toValues(s: MailSettings): MailValues {
  const sec =
    s.smtpSecurity === 'tls' || s.smtpSecurity === 'none'
      ? s.smtpSecurity
      : 'starttls'
  return {
    enabled: s.enabled,
    from: s.from,
    smtpHost: s.smtpHost,
    smtpPort: String(s.smtpPort || 587),
    smtpUsername: s.smtpUsername,
    smtpPassword: '',
    smtpSecurity: sec,
    smtpInsecureSkipVerify: s.smtpInsecureSkipVerify,
    timeoutSeconds: String(s.timeoutSeconds || 30),
  }
}

function toBody(v: MailValues): MailSettingsWritable {
  const port = Number.parseInt(v.smtpPort, 10)
  const timeout = Number.parseInt(v.timeoutSeconds, 10)
  return {
    enabled: v.enabled,
    from: v.from.trim(),
    smtpHost: v.smtpHost.trim(),
    smtpPort: Number.isFinite(port) && port > 0 ? port : 587,
    smtpUsername: v.smtpUsername.trim(),
    smtpPassword: v.smtpPassword,
    smtpSecurity: v.smtpSecurity,
    smtpInsecureSkipVerify: v.smtpInsecureSkipVerify,
    timeoutSeconds: Number.isFinite(timeout) && timeout > 0 ? timeout : 30,
  }
}

type MailSettingsFormProps = {
  settings: MailSettings
  readOnly: boolean
}

export function MailSettingsForm({
  settings,
  readOnly: noPermission,
}: MailSettingsFormProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const { data: me } = useMe()
  // Mail carries password reset links, so only a super administrator
  // decides where it goes (the server refuses anyone else).
  const superOnly = !noPermission && !me?.isSuper
  const readOnly = noPermission || superOnly
  const form = useForm<MailValues>({ values: toValues(settings) })
  const [testTo, setTestTo] = useState('')
  const [tested, setTested] = useState<MailTestResult | null>(null)

  const [from, smtpHost] = useWatch({
    control: form.control,
    name: ['from', 'smtpHost'],
  })

  const save = useMutation({
    ...updateMailSettingsMutation(),
    onSuccess: async () => {
      await queryClient.invalidateQueries({
        queryKey: getSystemSettingsQueryKey(),
      })
      toast.success(t('Settings saved'))
    },
  })

  const test = useMutation({
    ...testMailSettingsMutation(),
    onMutate: () => setTested(null),
    onSuccess: (result) => setTested(result),
  })

  const canTest = Boolean(from.trim() && smtpHost.trim())

  return (
    <SettingsForm
      form={form}
      onSubmit={(values) => save.mutate({ body: toBody(values) })}
      readOnly={readOnly}
      saving={save.isPending}
    >
      {superOnly && (
        <p className='text-sm text-muted-foreground' data-settings-span='full'>
          {t(
            'Only a super administrator can change mail settings: password reset links are sent by mail.'
          )}
        </p>
      )}

      <SwitchField
        control={form.control}
        name='enabled'
        label={t('Override SMTP mail settings from console')}
        description={t(
          'When enabled, outgoing verification and password reset emails use these SMTP settings immediately without restarting.'
        )}
      />

      <SettingsGroup title={t('SMTP server')}>
        <TextField
          control={form.control}
          name='from'
          label={t('From address')}
          hint={t(
            'RFC 5322 sender address, e.g. Suno2API <no-reply@example.com>.'
          )}
          placeholder='Suno2API <no-reply@example.com>'
          full
        />

        <TextField
          control={form.control}
          name='smtpHost'
          label={t('SMTP host')}
          placeholder='smtp.example.com'
          mono
        />

        <TextField
          control={form.control}
          name='smtpPort'
          label={t('SMTP port')}
          placeholder='587'
          mono
        />

        <FormField
          control={form.control}
          name='smtpSecurity'
          render={({ field }) => (
            <FormItem className='min-w-0'>
              <FormLabel>{t('Security')}</FormLabel>
              <Select
                value={field.value}
                onValueChange={field.onChange}
                disabled={readOnly}
              >
                <FormControl>
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                </FormControl>
                <SelectContent>
                  <SelectItem value='starttls'>
                    {t('STARTTLS (recommended, port 587)')}
                  </SelectItem>
                  <SelectItem value='tls'>
                    {t('Implicit TLS / SSL (port 465)')}
                  </SelectItem>
                  <SelectItem value='none'>
                    {t('None (local relay / Mailpit)')}
                  </SelectItem>
                </SelectContent>
              </Select>
              <FormDescription>
                {t(
                  'Transport encryption used when connecting to the SMTP server.'
                )}
              </FormDescription>
            </FormItem>
          )}
        />

        <TextField
          control={form.control}
          name='timeoutSeconds'
          label={t('Timeout (seconds)')}
          hint={t('5–120 seconds (default 30).')}
          placeholder='30'
          mono
        />
      </SettingsGroup>

      <SettingsGroup title={t('Authentication & TLS')}>
        <TextField
          control={form.control}
          name='smtpUsername'
          label={t('SMTP username')}
          placeholder='no-reply@example.com'
          mono
        />

        <FormField
          control={form.control}
          name='smtpPassword'
          render={({ field }) => (
            <FormItem className='min-w-0'>
              <FormLabel>{t('SMTP password')}</FormLabel>
              <FormControl>
                <PasswordInput
                  {...field}
                  placeholder={
                    settings.smtpPasswordSet
                      ? t('Stored (leave blank to keep)')
                      : t('Enter SMTP password or app password')
                  }
                  autoComplete='new-password'
                  disabled={readOnly}
                />
              </FormControl>
              <FormDescription>
                {settings.smtpPasswordSet
                  ? t(
                      'Encrypted at rest. Leave blank to keep the current password.'
                    )
                  : t('Encrypted at rest before saving.')}
              </FormDescription>
            </FormItem>
          )}
        />

        <SwitchField
          control={form.control}
          name='smtpInsecureSkipVerify'
          label={t('Skip TLS certificate verification')}
          description={t(
            'Only enable for self-signed certificates on private or test SMTP servers.'
          )}
        />
      </SettingsGroup>

      {!readOnly && (
        <SettingsGroup title={t('Test delivery')}>
          <div data-settings-span='full' className='flex flex-col gap-3'>
            <p className='text-xs text-muted-foreground'>
              {t(
                'Send a test email with the current form values before saving.'
              )}
            </p>
            <div className='flex flex-col gap-2 sm:flex-row sm:items-center'>
              <Input
                type='email'
                value={testTo}
                onChange={(e) => setTestTo(e.target.value)}
                placeholder={me?.user?.email || 'admin@example.com'}
                className='sm:max-w-xs'
                aria-label={t('Recipient email')}
              />
              <Button
                type='button'
                variant='outline'
                size='sm'
                disabled={!canTest || test.isPending}
                onClick={() =>
                  test.mutate({
                    body: {
                      mail: toBody(form.getValues()),
                      to: testTo.trim(),
                    },
                  })
                }
              >
                {test.isPending ? (
                  <Loader2 className='size-4 animate-spin' />
                ) : (
                  <Send className='size-4' />
                )}
                {t('Send test email')}
              </Button>
            </div>

            {tested && (
              <div
                className={
                  tested.ok
                    ? 'flex items-start gap-2 rounded-md border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-xs text-emerald-700 dark:text-emerald-300'
                    : 'flex items-start gap-2 rounded-md border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive'
                }
              >
                {tested.ok ? (
                  <CheckCircle2 className='mt-0.5 size-4 shrink-0' />
                ) : (
                  <AlertCircle className='mt-0.5 size-4 shrink-0' />
                )}
                <span>
                  {tested.ok
                    ? t('Test email sent to {{to}} ({{ms}} ms).', {
                        to: tested.to,
                        ms: tested.latencyMs,
                      })
                    : tested.error || t('Failed to send test email.')}
                </span>
              </div>
            )}
          </div>
        </SettingsGroup>
      )}
    </SettingsForm>
  )
}
