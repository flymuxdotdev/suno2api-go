import { useState } from 'react'
import { useForm, useWatch } from 'react-hook-form'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import {
  getSystemSettingsQueryKey,
  testVoiceSettingsMutation,
  updateVoiceSettingsMutation,
} from '@/client/@tanstack/react-query.gen'
import type {
  VoiceSettings,
  VoiceSettingsWritable,
  VoiceTestResult,
} from '@/client/types.gen'
import { msg } from '@/i18n/msg'
import type { TFunction } from 'i18next'
import {
  AlertCircle,
  AlertTriangle,
  CheckCircle2,
  Loader2,
  PlugZap,
} from 'lucide-react'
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

type VoiceValues = {
  enabled: boolean
  provider: string
  baseUrl: string
  /** A new API key; empty keeps the stored one unless target changes. */
  apiKey: string
  timeoutSeconds: string
  /** Cloning model; empty is the provider's default. */
  model: string
}

type VoiceProvider = NonNullable<VoiceSettings['providers']>[number]

/** Provider labels, by identifier; an unknown one is shown as its id. */
const PROVIDER_LABELS: Record<string, string> = {
  volcengine: msg('Volcengine (Doubao)'),
  siliconflow: msg('SiliconFlow'),
}

function providerLabel(t: TFunction, id: string): string {
  const label = PROVIDER_LABELS[id]
  return label ? t(label) : id
}

/** The models of a provider, as the server lists them. */
function modelsOf(
  providers: VoiceProvider[],
  provider: string
): readonly string[] {
  return providers.find((p) => p.id === provider)?.models ?? []
}

function toValues(s: VoiceSettings): VoiceValues {
  return {
    enabled: s.enabled,
    provider: s.provider || 'volcengine',
    baseUrl: s.baseUrl,
    apiKey: '',
    timeoutSeconds: String(s.timeoutSeconds || 60),
    model: s.model || '',
  }
}

function toBody(
  v: VoiceValues,
  providers: VoiceProvider[]
): VoiceSettingsWritable {
  const timeout = Number.parseInt(v.timeoutSeconds, 10)
  const provider = v.provider || providers[0]?.id || 'volcengine'
  return {
    enabled: v.enabled,
    provider,
    baseUrl: v.baseUrl.trim(),
    apiKey: v.apiKey,
    timeoutSeconds: Number.isFinite(timeout) ? timeout : 60,
    // Only the chosen provider's models; a model left over from another
    // provider is dropped rather than refused by the server.
    model: modelsOf(providers, provider).includes(v.model) ? v.model : '',
  }
}

type VoiceSettingsFormProps = {
  settings: VoiceSettings
  readOnly: boolean
}

export function VoiceSettingsForm({
  settings,
  readOnly,
}: VoiceSettingsFormProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const form = useForm<VoiceValues>({ values: toValues(settings) })
  const [tested, setTested] = useState<VoiceTestResult | null>(null)

  const [apiKey, provider, baseUrl] = useWatch({
    control: form.control,
    name: ['apiKey', 'provider', 'baseUrl'],
  })
  const providers = settings.providers ?? []
  const models = modelsOf(providers, provider)
  // The server keeps the stored key only for the stored provider and
  // endpoint; a new one takes a new key, for a test as for a save.
  const targetChanged =
    (provider || 'volcengine') !== (settings.provider || 'volcengine') ||
    baseUrl.trim() !== settings.baseUrl

  const save = useMutation({
    ...updateVoiceSettingsMutation(),
    onSuccess: async () => {
      await queryClient.invalidateQueries({
        queryKey: getSystemSettingsQueryKey(),
      })
      toast.success(t('Settings saved'))
    },
  })

  const test = useMutation({
    ...testVoiceSettingsMutation(),
    onMutate: () => setTested(null),
    onSuccess: (result) => setTested(result),
  })

  const canTest = Boolean(
    apiKey.trim() || (settings.apiKeySet && !targetChanged)
  )

  return (
    <SettingsForm
      form={form}
      onSubmit={(values) => save.mutate({ body: toBody(values, providers) })}
      readOnly={readOnly}
      saving={save.isPending}
    >
      {!settings.aacSupported && (
        <div
          data-settings-span='full'
          className='flex items-start gap-2 rounded-lg border border-amber-500/30 bg-amber-500/10 p-3 text-xs text-amber-800 dark:text-amber-300'
        >
          <AlertTriangle className='mt-0.5 size-4 shrink-0' />
          <span>
            {t(
              'This server binary was built without AAC decoding (-tags aacfdk). Rebuild with AAC support before enabling voice cloning.'
            )}
          </span>
        </div>
      )}

      <SwitchField
        control={form.control}
        name='enabled'
        disabled={!settings.aacSupported}
        label={t('Enable voice cloning')}
        description={t(
          'Allow /v0/voices* enrolment and automatic voice rebuilding across upstream accounts.'
        )}
      />

      <SettingsGroup title={t('Provider')}>
        <FormField
          control={form.control}
          name='provider'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Cloning provider')}</FormLabel>
              <Select
                value={field.value}
                onValueChange={(next) => {
                  field.onChange(next)
                  // Another provider has other models and another
                  // endpoint, and the stored key is not for it: a test
                  // of the old target says nothing about the new one.
                  form.setValue('model', '')
                  form.setValue('baseUrl', '')
                  setTested(null)
                }}
                disabled={readOnly}
              >
                <FormControl>
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                </FormControl>
                <SelectContent>
                  {providers.map((p) => (
                    <SelectItem key={p.id} value={p.id}>
                      {providerLabel(t, p.id)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </FormItem>
          )}
        />

        {models.length > 0 && (
          <FormField
            control={form.control}
            name='model'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Cloning model')}</FormLabel>
                <Select
                  value={field.value || models[0]}
                  onValueChange={field.onChange}
                  disabled={readOnly}
                >
                  <FormControl>
                    <SelectTrigger>
                      <SelectValue />
                    </SelectTrigger>
                  </FormControl>
                  <SelectContent>
                    {models.map((m) => (
                      <SelectItem key={m} value={m}>
                        {m}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </FormItem>
            )}
          />
        )}

        <TextField
          control={form.control}
          name='timeoutSeconds'
          label={t('Synthesis timeout (seconds)')}
          placeholder='60'
          mono
          hint={t('Whole synthesis timeout between 5 and 300 seconds.')}
        />

        <TextField
          control={form.control}
          name='baseUrl'
          label={t('API endpoint')}
          placeholder={t('Provider default')}
          mono
          full
          hint={t('Leave empty to use the provider’s default endpoint.')}
          addon={
            !readOnly && (
              <Button
                type='button'
                variant='outline'
                disabled={test.isPending || !canTest}
                onClick={() =>
                  test.mutate({ body: toBody(form.getValues(), providers) })
                }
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

        <FormField
          control={form.control}
          name='apiKey'
          render={({ field }) => (
            <FormItem data-settings-span='full'>
              <FormLabel>{t('API key')}</FormLabel>
              <FormControl>
                <PasswordInput
                  {...field}
                  readOnly={readOnly}
                  autoComplete='new-password'
                  placeholder={
                    settings.apiKeySet && !targetChanged
                      ? t('Saved — leave empty to keep the stored key')
                      : t('Enter the provider API key')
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
                {t('Connected ({{ms}} ms)', { ms: tested.latencyMs })}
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
