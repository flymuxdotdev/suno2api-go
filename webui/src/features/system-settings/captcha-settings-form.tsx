import { useState } from 'react'
import { useForm, useWatch } from 'react-hook-form'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import {
  getSystemSettingsQueryKey,
  testCaptchaSettingsMutation,
  updateCaptchaSettingsMutation,
} from '@/client/@tanstack/react-query.gen'
import type {
  CaptchaSettings,
  CaptchaSettingsWritable,
  CaptchaTestResult,
} from '@/client/types.gen'
import { AlertCircle, CheckCircle2, Loader2, PlugZap } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
} from '@/components/ui/form'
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

type CaptchaValues = {
  enabled: boolean
  provider: string
  baseUrl: string
  /** A new client key; empty keeps the stored one. */
  clientKey: string
  timeoutSeconds: string
}

function toValues(s: CaptchaSettings): CaptchaValues {
  return {
    enabled: s.enabled,
    provider: s.provider || 'yescaptcha',
    baseUrl: s.baseUrl,
    clientKey: '',
    timeoutSeconds: String(s.timeoutSeconds || 120),
  }
}

function toBody(v: CaptchaValues): CaptchaSettingsWritable {
  const timeout = Number.parseInt(v.timeoutSeconds, 10)
  return {
    enabled: v.enabled,
    provider: v.provider || 'yescaptcha',
    baseUrl: v.baseUrl.trim(),
    clientKey: v.clientKey,
    timeoutSeconds: Number.isFinite(timeout) ? timeout : 120,
  }
}

type CaptchaSettingsFormProps = {
  settings: CaptchaSettings
  readOnly: boolean
}

export function CaptchaSettingsForm({
  settings,
  readOnly,
}: CaptchaSettingsFormProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const form = useForm<CaptchaValues>({ values: toValues(settings) })
  const [tested, setTested] = useState<CaptchaTestResult | null>(null)

  const [clientKey] = useWatch({
    control: form.control,
    name: ['clientKey'],
  })

  const save = useMutation({
    ...updateCaptchaSettingsMutation(),
    onSuccess: async () => {
      await queryClient.invalidateQueries({
        queryKey: getSystemSettingsQueryKey(),
      })
      toast.success(t('Settings saved'))
    },
  })

  const test = useMutation({
    ...testCaptchaSettingsMutation(),
    onMutate: () => setTested(null),
    onSuccess: (result) => setTested(result),
  })

  const canTest = Boolean(clientKey.trim() || settings.clientKeySet)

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
        label={t('Enable captcha solver')}
        description={t(
          'Automatically solve Turnstile and hCaptcha challenges during Suno Studio generation.'
        )}
      />

      <SettingsGroup title={t('Provider')}>
        <FormField
          control={form.control}
          name='provider'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Solving platform')}</FormLabel>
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
                  <SelectItem value='yescaptcha'>YesCaptcha</SelectItem>
                </SelectContent>
              </Select>
            </FormItem>
          )}
        />

        <TextField
          control={form.control}
          name='timeoutSeconds'
          label={t('Solve timeout (seconds)')}
          placeholder='120'
          mono
          hint={t('Whole-solve budget between 10 and 600 seconds.')}
        />

        <TextField
          control={form.control}
          name='baseUrl'
          label={t('API endpoint')}
          placeholder='https://api.yescaptcha.com'
          mono
          full
          hint={t('Leave empty to use the default YesCaptcha endpoint.')}
          addon={
            !readOnly && (
              <Button
                type='button'
                variant='outline'
                disabled={test.isPending || !canTest}
                onClick={() => test.mutate({ body: toBody(form.getValues()) })}
              >
                {test.isPending ? (
                  <Loader2 className='animate-spin' />
                ) : (
                  <PlugZap />
                )}
                {t('Test & check balance')}
              </Button>
            )
          }
        />

        <FormField
          control={form.control}
          name='clientKey'
          render={({ field }) => (
            <FormItem data-settings-span='full'>
              <FormLabel>{t('Client key')}</FormLabel>
              <FormControl>
                <PasswordInput
                  {...field}
                  readOnly={readOnly}
                  autoComplete='new-password'
                  placeholder={
                    settings.clientKeySet
                      ? t('Saved — leave empty to keep the stored key')
                      : t('Enter the provider client key')
                  }
                />
              </FormControl>
              <FormDescription>
                {t('Encrypted at rest and never returned to the browser.')}
              </FormDescription>
            </FormItem>
          )}
        />

        {tested && (
          <div
            data-settings-span='full'
            className={
              tested.ok
                ? 'space-y-1 rounded-lg border border-emerald-500/30 bg-emerald-500/10 p-3 text-xs'
                : 'space-y-1 rounded-lg border border-destructive/30 bg-destructive/10 p-3 text-xs'
            }
          >
            {tested.ok ? (
              <p className='flex items-center gap-1.5 font-medium text-emerald-700 dark:text-emerald-400'>
                <CheckCircle2 className='size-4' />
                {t('Connected · Balance {{balance}} ({{ms}} ms)', {
                  balance: tested.balance,
                  ms: tested.latencyMs,
                })}
              </p>
            ) : (
              <p className='flex items-center gap-1.5 font-medium text-destructive'>
                <AlertCircle className='size-4' />
                {tested.error || t('Connection failed')}
              </p>
            )}
          </div>
        )}
      </SettingsGroup>
    </SettingsForm>
  )
}
