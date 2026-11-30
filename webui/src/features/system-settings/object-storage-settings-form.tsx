import { useState } from 'react'
import { useForm, useWatch } from 'react-hook-form'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import {
  getSystemSettingsQueryKey,
  testObjectStorageSettingsMutation,
  updateObjectStorageSettingsMutation,
} from '@/client/@tanstack/react-query.gen'
import type {
  ObjectStorageSettings,
  ObjectStorageSettingsWritable,
  ObjectStorageTestResult,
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

type StorageProvider = 's3' | 'ucloud_us3'

type StorageValues = {
  enabled: boolean
  provider: StorageProvider
  endpoint: string
  publicEndpoint: string
  region: string
  bucket: string
  accessKey: string
  /** A new secret key; empty keeps the stored one. */
  secretKey: string
  bucketLookup: 'auto' | 'path' | 'dns'
  keyPrefix: string
  createBucket: boolean
}

function toProvider(raw?: string): StorageProvider {
  return raw === 'ucloud_us3' ? 'ucloud_us3' : 's3'
}

function toValues(s: ObjectStorageSettings): StorageValues {
  const provider = toProvider(s.provider)
  const lookup =
    s.bucketLookup === 'path' || s.bucketLookup === 'dns'
      ? s.bucketLookup
      : 'auto'
  return {
    enabled: s.enabled,
    provider,
    endpoint: s.endpoint,
    publicEndpoint: s.publicEndpoint,
    region: s.region || (provider === 's3' ? 'us-east-1' : ''),
    bucket: s.bucket,
    accessKey: s.accessKey,
    secretKey: '',
    bucketLookup: lookup,
    keyPrefix: s.keyPrefix,
    createBucket: s.createBucket,
  }
}

function toBody(v: StorageValues): ObjectStorageSettingsWritable {
  const isUCloud = v.provider === 'ucloud_us3'
  return {
    enabled: v.enabled,
    provider: v.provider,
    endpoint: v.endpoint.trim(),
    publicEndpoint: v.publicEndpoint.trim(),
    region: v.region.trim() || (isUCloud ? '' : 'us-east-1'),
    bucket: v.bucket.trim(),
    accessKey: v.accessKey.trim(),
    secretKey: v.secretKey,
    bucketLookup: isUCloud ? 'dns' : v.bucketLookup,
    keyPrefix: v.keyPrefix.trim(),
    createBucket: isUCloud ? false : v.createBucket,
  }
}

type ObjectStorageSettingsFormProps = {
  settings: ObjectStorageSettings
  readOnly: boolean
}

export function ObjectStorageSettingsForm({
  settings,
  readOnly,
}: ObjectStorageSettingsFormProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const form = useForm<StorageValues>({ values: toValues(settings) })
  const [tested, setTested] = useState<ObjectStorageTestResult | null>(null)

  const [provider, endpoint, bucket, region, accessKey, secretKey] = useWatch({
    control: form.control,
    name: [
      'provider',
      'endpoint',
      'bucket',
      'region',
      'accessKey',
      'secretKey',
    ],
  })
  const isUCloud = provider === 'ucloud_us3'
  const storedProvider = toProvider(settings.provider)
  const providerChanged = provider !== storedProvider

  const save = useMutation({
    ...updateObjectStorageSettingsMutation(),
    onSuccess: async () => {
      await queryClient.invalidateQueries({
        queryKey: getSystemSettingsQueryKey(),
      })
      toast.success(t('Settings saved'))
    },
  })

  const test = useMutation({
    ...testObjectStorageSettingsMutation(),
    onMutate: () => setTested(null),
    onSuccess: (result) => setTested(result),
  })

  const canTest = Boolean(
    endpoint.trim() &&
    bucket.trim() &&
    accessKey.trim() &&
    (!isUCloud || region.trim()) &&
    (secretKey.trim() || (settings.secretKeySet && !providerChanged))
  )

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
        label={t('Override object storage from console')}
        description={t(
          'When off, object storage is disabled and generated audio will not be uploaded.'
        )}
      />

      <SettingsGroup title={t('Storage connection')}>
        <FormField
          control={form.control}
          name='provider'
          render={({ field }) => (
            <FormItem data-settings-span='full'>
              <FormLabel>{t('Storage provider')}</FormLabel>
              <Select
                value={field.value}
                onValueChange={(next) => {
                  field.onChange(next)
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
                  <SelectItem value='s3'>
                    {t('S3-compatible (AWS / R2 / MinIO / RustFS)')}
                  </SelectItem>
                  <SelectItem value='ucloud_us3'>
                    {t('UCloud US3 (Native / CDN)')}
                  </SelectItem>
                </SelectContent>
              </Select>
              <FormDescription>
                {isUCloud
                  ? t(
                      'Uses UCloud US3 native uploads and native private URL signing (supports bound CDN domains).'
                    )
                  : t(
                      'Uses standard S3 SigV4 APIs for AWS S3, Cloudflare R2, MinIO, RustFS, and compatible stores.'
                    )}
              </FormDescription>
            </FormItem>
          )}
        />

        <TextField
          control={form.control}
          name='endpoint'
          label={t('Endpoint URL')}
          placeholder={
            isUCloud
              ? 'https://<bucket>.internal-us-ca.ufileos.com'
              : 'https://s3.us-east-1.amazonaws.com'
          }
          mono
          full
          hint={
            isUCloud
              ? t(
                  'Native US3 bucket domain for server uploads and reads (internal domain recommended).'
                )
              : undefined
          }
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
                {t('Test connection')}
              </Button>
            )
          }
        />

        <TextField
          control={form.control}
          name='publicEndpoint'
          label={t('Public endpoint URL')}
          placeholder='https://cdn.example.com'
          mono
          full
          hint={
            isUCloud
              ? t(
                  'Optional. US3 public domain or bound CDN domain used when signing private download URLs.'
                )
              : t(
                  'Optional. Used when signing presigned download URLs for clients.'
                )
          }
        />

        <TextField
          control={form.control}
          name='bucket'
          label={t('Bucket')}
          placeholder='suno2api'
          mono
        />

        <TextField
          control={form.control}
          name='region'
          label={t('Region')}
          placeholder={isUCloud ? 'us-ca' : 'us-east-1'}
          hint={
            isUCloud
              ? t(
                  'US3 region code (e.g. us-ca, cn-bj). Also used for client upload sessions.'
                )
              : undefined
          }
          mono
        />

        {!isUCloud && (
          <FormField
            control={form.control}
            name='bucketLookup'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Bucket lookup')}</FormLabel>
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
                    <SelectItem value='auto'>auto</SelectItem>
                    <SelectItem value='path'>path (MinIO / RustFS)</SelectItem>
                    <SelectItem value='dns'>
                      dns (AWS S3 / OSS / R2)
                    </SelectItem>
                  </SelectContent>
                </Select>
              </FormItem>
            )}
          />
        )}

        <TextField
          control={form.control}
          name='keyPrefix'
          label={t('Key prefix')}
          placeholder='suno/'
          mono
        />

        <TextField
          control={form.control}
          name='accessKey'
          label={t('Access key')}
          placeholder={isUCloud ? 'TOKEN_...' : undefined}
          mono
        />

        <FormField
          control={form.control}
          name='secretKey'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Secret key')}</FormLabel>
              <FormControl>
                <PasswordInput
                  {...field}
                  readOnly={readOnly}
                  autoComplete='new-password'
                  placeholder={
                    settings.secretKeySet && !providerChanged
                      ? t('Saved — leave empty to keep the stored secret')
                      : t('Enter the secret key')
                  }
                />
              </FormControl>
              <FormDescription>
                {t('Encrypted at rest and never returned to the browser.')}
              </FormDescription>
            </FormItem>
          )}
        />

        {!isUCloud && (
          <SwitchField
            control={form.control}
            name='createBucket'
            label={t('Create bucket if missing')}
            description={t(
              'Automatically create the target bucket on first use when it does not exist.'
            )}
          />
        )}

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
                {tested.bucketExists
                  ? t('Connected · Bucket exists ({{ms}} ms)', {
                      ms: tested.latencyMs,
                    })
                  : t('Connected · Bucket does not exist yet ({{ms}} ms)', {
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
