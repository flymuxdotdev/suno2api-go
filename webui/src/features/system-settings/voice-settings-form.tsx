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
  openai_compatible: msg('OpenAI-compatible (Self-hosted)'),
}

function providerLabel(t: TFunction, id: string): string {
  const label = PROVIDER_LABELS[id]
  return label ? t(label) : id
}

function findProvider(
  providers: VoiceProvider[],
  provider: string
): VoiceProvider | undefined {
  return providers.find((p) => p.id === provider)
}

/** The models of a provider, as the server lists them. */
function modelsOf(
  providers: VoiceProvider[],
  provider: string
): readonly string[] {
  return findProvider(providers, provider)?.models ?? []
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
  const info = findProvider(providers, provider)
  const model = info?.customModel
    ? v.model.trim()
    : modelsOf(providers, provider).includes(v.model)
      ? v.model
      : ''
  return {
    enabled: v.enabled,
    provider,
    baseUrl: v.baseUrl.trim(),
    apiKey: v.apiKey,
    timeoutSeconds: Number.isFinite(timeout) ? timeout : 60,
    model,
  }
}

type VoiceSettingsFormProps = {
  settings: VoiceSettings
  readOnly: boolean
}

type VoiceTestedState = {
  snapshotKey: string
  result: VoiceTestResult
}

function voiceTestBodySnapshotKey(body: VoiceSettingsWritable): string {
  return JSON.stringify({
    provider: body.provider,
    baseUrl: body.baseUrl,
    model: body.model,
    apiKey: body.apiKey,
    timeoutSeconds: body.timeoutSeconds,
  })
}

export function VoiceSettingsForm({
  settings,
  readOnly,
}: VoiceSettingsFormProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const form = useForm<VoiceValues>({ values: toValues(settings) })
  const [tested, setTested] = useState<VoiceTestedState | null>(null)

  const [apiKey, provider, baseUrl, model, timeoutSeconds] = useWatch({
    control: form.control,
    name: ['apiKey', 'provider', 'baseUrl', 'model', 'timeoutSeconds'],
  })
  const providers = settings.providers ?? []
  const currentProvider = findProvider(providers, provider)
  const models = currentProvider?.models ?? []
  const isCustomModel = Boolean(currentProvider?.customModel)
  const isOptionalApiKey = Boolean(currentProvider?.optionalApiKey)
  const requiresBaseUrl = Boolean(currentProvider?.requiresBaseUrl)
  const currentSnapshotKey = voiceTestBodySnapshotKey(
    toBody(
      {
        enabled: false,
        provider,
        baseUrl,
        model,
        apiKey,
        timeoutSeconds,
      },
      providers
    )
  )
  const visibleTested =
    tested && tested.snapshotKey === currentSnapshotKey ? tested.result : null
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
    onSuccess: (result, variables) => {
      if (!variables.body) {
        setTested(null)
        return
      }
      setTested({
        snapshotKey: voiceTestBodySnapshotKey(variables.body),
        result,
      })
    },
  })

  const hasEndpoint = !requiresBaseUrl || Boolean(baseUrl.trim())
  const hasCredentials =
    isOptionalApiKey ||
    Boolean(apiKey.trim() || (settings.apiKeySet && !targetChanged))
  const canTest = hasEndpoint && hasCredentials

  return (
    <SettingsForm
      form={form}
      onSubmit={(values) => {
        const selectedProvider = findProvider(
          providers,
          values.provider || providers[0]?.id || 'volcengine'
        )
        if (
          values.enabled &&
          selectedProvider?.requiresBaseUrl &&
          !values.baseUrl.trim()
        ) {
          form.setError('baseUrl', {
            message: t('API endpoint is required.'),
          })
          return
        }
        save.mutate({ body: toBody(values, providers) })
      }}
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
        label={t('Enable automatic voice rebuilding')}
        description={t(
          'Single-account /v0/voices* enrolment works without a cloner. Enable this to rebuild voices across upstream accounts automatically.'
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
                  // Another provider has other models, another endpoint, and
                  // must never receive an API key typed for the previous target.
                  form.setValue('model', '')
                  form.setValue('baseUrl', '')
                  form.setValue('apiKey', '')
                  form.clearErrors('baseUrl')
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

        {isCustomModel ? (
          <TextField
            control={form.control}
            name='model'
            label={t('Cloning model')}
            placeholder='IndexTeam/IndexTTS-2'
            mono
            hint={t(
              'Optional model identifier sent to your OpenAI-compatible TTS server.'
            )}
          />
        ) : (
          models.length > 0 && (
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
          )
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
          placeholder={
            requiresBaseUrl
              ? 'http://127.0.0.1:8080/v1'
              : t('Provider default')
          }
          mono
          full
          hint={
            requiresBaseUrl
              ? t(
                  'Self-hosted OpenAI-compatible /audio/speech endpoint (HTTP/HTTPS, localhost, or private IP). /audio/speech is appended once automatically.'
                )
              : t('Leave empty to use the provider’s default endpoint.')
          }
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
              <FormLabel>
                {isOptionalApiKey ? t('API key (optional)') : t('API key')}
              </FormLabel>
              <FormControl>
                <PasswordInput
                  {...field}
                  readOnly={readOnly}
                  autoComplete='new-password'
                  placeholder={
                    settings.apiKeySet && !targetChanged
                      ? t('Saved — leave empty to keep the stored key')
                      : isOptionalApiKey
                        ? t('Optional bearer token for self-hosted TTS')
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

        {visibleTested && (
          <div
            data-settings-span='full'
            className={
              visibleTested.ok
                ? 'space-y-1 rounded-lg border border-emerald-500/30 bg-emerald-500/10 p-3 text-xs'
                : 'space-y-1 rounded-lg border border-destructive/30 bg-destructive/10 p-3 text-xs'
            }
          >
            {visibleTested.ok ? (
              <p className='flex items-center gap-1.5 font-medium text-emerald-700 dark:text-emerald-400'>
                <CheckCircle2 className='size-4' />
                {t('Connected ({{ms}} ms)', { ms: visibleTested.latencyMs })}
              </p>
            ) : (
              <p className='flex items-center gap-1.5 font-medium text-destructive'>
                <AlertCircle className='size-4' />
                {visibleTested.error || t('Connection failed')}
              </p>
            )}
          </div>
        )}
      </SettingsGroup>
    </SettingsForm>
  )
}
