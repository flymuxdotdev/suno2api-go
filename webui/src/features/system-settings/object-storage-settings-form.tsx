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

type StorageProvider = 's3' | 'ucloud_us3' | 'qiniu_kodo'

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
  if (raw === 'ucloud_us3') return 'ucloud_us3'
  if (raw === 'qiniu_kodo') return 'qiniu_kodo'
  return 's3'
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
  const isS3 = v.provider === 's3'
  return {
    enabled: v.enabled,
    provider: v.provider,
    endpoint: (v.endpoint ?? '').trim(),
    publicEndpoint: (v.publicEndpoint ?? '').trim(),
    // UCloud US3 and Qiniu Kodo take no S3 region.
    region: isS3 ? (v.region ?? '').trim() || 'us-east-1' : '',
    bucket: (v.bucket ?? '').trim(),
    accessKey: (v.accessKey ?? '').trim(),
    secretKey: v.secretKey ?? '',
    bucketLookup: isS3 ? v.bucketLookup : 'dns',
    keyPrefix: (v.keyPrefix ?? '').trim(),
    createBucket: isS3 ? v.createBucket : false,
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

  const storedProvider = toProvider(settings.provider)
  const [
    provider = storedProvider,
    endpoint = '',
    publicEndpoint = '',
    bucket = '',
    accessKey = '',
    secretKey = '',
  ] = useWatch({
    control: form.control,
    name: [
      'provider',
      'endpoint',
      'publicEndpoint',
      'bucket',
      'accessKey',
      'secretKey',
    ],
  })
  const isS3 = provider === 's3'
  const isUCloud = provider === 'ucloud_us3'
  const isQiniu = provider === 'qiniu_kodo'
  const providerChanged = provider !== storedProvider
  const normalizeEndpoint = (raw: string) =>
    raw.trim().replace(/\/+$/, '').toLowerCase()
  const targetChanged =
    providerChanged ||
    normalizeEndpoint(endpoint) !== normalizeEndpoint(settings.endpoint) ||
    accessKey.trim() !== settings.accessKey.trim() ||
    (isQiniu &&
      normalizeEndpoint(publicEndpoint) !==
        normalizeEndpoint(settings.publicEndpoint))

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
    (isQiniu ? publicEndpoint.trim() : endpoint.trim()) &&
    bucket.trim() &&
    accessKey.trim() &&
    (secretKey.trim() || (settings.secretKeySet && !targetChanged))
  )

  const testButton = !readOnly && (
    <Button
      type='button'
      variant='outline'
      disabled={test.isPending || !canTest}
      onClick={() => test.mutate({ body: toBody(form.getValues()) })}
    >
      {test.isPending ? <Loader2 className='animate-spin' /> : <PlugZap />}
      {t('Test connection')}
    </Button>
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
                  const nextProvider = toProvider(next)
                  field.onChange(nextProvider)
                  form.setValue(
                    'endpoint',
                    nextProvider === storedProvider ? settings.endpoint : '',
                    { shouldDirty: true }
                  )
                  form.setValue(
                    'publicEndpoint',
                    nextProvider === storedProvider
                      ? settings.publicEndpoint
                      : '',
                    { shouldDirty: true }
                  )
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
                  <SelectItem value='qiniu_kodo'>
                    {t('Qiniu Kodo (Native / CDN)')}
                  </SelectItem>
                </SelectContent>
              </Select>
              <FormDescription>
                {isQiniu
                  ? t(
                      'Uses Qiniu Kodo native uploads and native private download signing on your bound CDN domain.'
                    )
                  : isUCloud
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

        {isQiniu ? (
          <>
            <TextField
              key='publicEndpoint'
              control={form.control}
              name='publicEndpoint'
              label={t('Download domain (CDN)')}
              placeholder='https://cdn.example.com'
              mono
              full
              hint={t(
                'Required. Bound Qiniu CDN or origin domain used for reads and private download URLs (HTTPS custom domain recommended).'
              )}
              addon={testButton}
            />

            <TextField
              key='endpoint'
              control={form.control}
              name='endpoint'
              label={t('Upload endpoint URL')}
              placeholder='https://up-z0.qiniup.com'
              mono
              full
              hint={t(
                'Optional. Leave empty to auto-discover the regional upload host via Qiniu UC.'
              )}
            />
          </>
        ) : (
          <>
            <TextField
              key='endpoint'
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
              addon={testButton}
            />

            <TextField
              key='publicEndpoint'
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
          </>
        )}

        <TextField
          control={form.control}
          name='bucket'
          label={t('Bucket')}
          placeholder='suno2api'
          mono
        />

        {isS3 && (
          <TextField
            control={form.control}
            name='region'
            label={t('Region')}
            placeholder='us-east-1'
            mono
          />
        )}

        {isS3 && (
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
                    <SelectItem value='dns'>dns (AWS S3 / OSS / R2)</SelectItem>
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
                    settings.secretKeySet && !targetChanged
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

        {isS3 && (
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
