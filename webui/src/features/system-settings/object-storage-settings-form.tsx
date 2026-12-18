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
import {
  AlertCircle,
  CheckCircle2,
  FolderOpen,
  Info,
  Loader2,
  PlugZap,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { Badge } from '@/components/ui/badge'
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

type StorageProvider = 'filesystem' | 's3' | 'ucloud_us3' | 'qiniu_kodo'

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
  publicRead: boolean
}

type TestedSnapshot = {
  snapshotKey: string
  provider: StorageProvider
  result: ObjectStorageTestResult
}

function toProvider(raw?: string): StorageProvider {
  if (raw === 'filesystem') return 'filesystem'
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
    publicRead: s.publicRead,
  }
}

function toBody(v: StorageValues): ObjectStorageSettingsWritable {
  const isFilesystem = v.provider === 'filesystem'
  const isS3 = v.provider === 's3'
  if (isFilesystem) {
    return {
      enabled: v.enabled,
      provider: v.provider,
      endpoint: '',
      publicEndpoint: (v.publicEndpoint ?? '').trim(),
      region: '',
      bucket: '',
      accessKey: '',
      secretKey: '',
      bucketLookup: 'auto',
      keyPrefix: (v.keyPrefix ?? '').trim(),
      createBucket: false,
      publicRead: v.publicRead,
    }
  }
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
    publicRead: v.publicRead,
  }
}

function testSnapshotKey(body: ObjectStorageSettingsWritable): string {
  return JSON.stringify({
    provider: body.provider,
    endpoint: body.endpoint,
    publicEndpoint: body.publicEndpoint,
    region: body.region,
    bucket: body.bucket,
    accessKey: body.accessKey,
    secretKey: body.secretKey,
    bucketLookup: body.bucketLookup,
    keyPrefix: body.keyPrefix,
    createBucket: body.createBucket,
    publicRead: body.publicRead,
  })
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
  const [tested, setTested] = useState<TestedSnapshot | null>(null)

  const storedProvider = toProvider(settings.provider)
  const watched = useWatch({ control: form.control })
  const currentValues: StorageValues = {
    enabled: watched.enabled ?? settings.enabled,
    provider: toProvider(watched.provider ?? storedProvider),
    endpoint: watched.endpoint ?? '',
    publicEndpoint: watched.publicEndpoint ?? '',
    region: watched.region ?? '',
    bucket: watched.bucket ?? '',
    accessKey: watched.accessKey ?? '',
    secretKey: watched.secretKey ?? '',
    bucketLookup:
      watched.bucketLookup === 'path' || watched.bucketLookup === 'dns'
        ? watched.bucketLookup
        : 'auto',
    keyPrefix: watched.keyPrefix ?? '',
    createBucket: watched.createBucket ?? false,
    publicRead: watched.publicRead ?? false,
  }
  const {
    provider,
    endpoint,
    publicEndpoint,
    bucket,
    accessKey,
    secretKey,
  } = currentValues

  const isFilesystem = provider === 'filesystem'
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

  const currentSnapshotKey = testSnapshotKey(toBody(currentValues))
  const visibleTested =
    tested &&
    tested.provider === provider &&
    tested.snapshotKey === currentSnapshotKey
      ? tested.result
      : null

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
    onSuccess: (result, variables) => {
      const body = variables.body
      if (!body) {
        setTested(null)
        return
      }
      setTested({
        snapshotKey: testSnapshotKey(body),
        provider: toProvider(body.provider),
        result,
      })
    },
  })

  const localDir = (settings.localDir ?? '').trim()
  const effectiveProvider = (settings.effectiveProvider ?? '').trim()
  const isFallbackActive =
    !settings.enabled && effectiveProvider === 'filesystem'

  const effectiveProviderLabel = (() => {
    switch (effectiveProvider) {
      case 'filesystem':
        return t('Local Filesystem')
      case 's3':
        return t('S3-compatible')
      case 'ucloud_us3':
        return 'UCloud US3'
      case 'qiniu_kodo':
        return t('Qiniu Kodo')
      default:
        return t('Not configured')
    }
  })()

  const canTest = isFilesystem
    ? Boolean(localDir)
    : Boolean(
        (isQiniu ? publicEndpoint.trim() : endpoint.trim()) &&
          bucket.trim() &&
          accessKey.trim() &&
          (secretKey.trim() || (settings.secretKeySet && !targetChanged))
      )

  const handleProviderChange = (next: string) => {
    const nextProvider = toProvider(next)
    const dirtyOpts = { shouldDirty: true }
    if (nextProvider === storedProvider) {
      const restored = toValues(settings)
      form.setValue('provider', restored.provider, dirtyOpts)
      form.setValue('endpoint', restored.endpoint, dirtyOpts)
      form.setValue('publicEndpoint', restored.publicEndpoint, dirtyOpts)
      form.setValue('region', restored.region, dirtyOpts)
      form.setValue('bucket', restored.bucket, dirtyOpts)
      form.setValue('accessKey', restored.accessKey, dirtyOpts)
      form.setValue('secretKey', '', dirtyOpts)
      form.setValue('bucketLookup', restored.bucketLookup, dirtyOpts)
      form.setValue('keyPrefix', restored.keyPrefix, dirtyOpts)
      form.setValue('createBucket', restored.createBucket, dirtyOpts)
      form.setValue('publicRead', restored.publicRead, dirtyOpts)
    } else {
      form.setValue('provider', nextProvider, dirtyOpts)
      form.setValue('endpoint', '', dirtyOpts)
      form.setValue('publicEndpoint', '', dirtyOpts)
      form.setValue('region', nextProvider === 's3' ? 'us-east-1' : '', dirtyOpts)
      form.setValue('bucket', '', dirtyOpts)
      form.setValue('accessKey', '', dirtyOpts)
      form.setValue('secretKey', '', dirtyOpts)
      form.setValue(
        'bucketLookup',
        nextProvider === 's3' || nextProvider === 'filesystem' ? 'auto' : 'dns',
        dirtyOpts
      )
      form.setValue('keyPrefix', '', dirtyOpts)
      form.setValue('createBucket', false, dirtyOpts)
      form.setValue('publicRead', false, dirtyOpts)
    }
    setTested(null)
  }

  const testButton = !readOnly && (
    <Button
      type='button'
      variant='outline'
      disabled={test.isPending || !canTest}
      onClick={() => test.mutate({ body: toBody(form.getValues()) })}
    >
      {test.isPending ? <Loader2 className='animate-spin' /> : <PlugZap />}
      {isFilesystem ? t('Test read/write') : t('Test connection')}
    </Button>
  )

  return (
    <SettingsForm
      form={form}
      onSubmit={(values) => save.mutate({ body: toBody(values) })}
      readOnly={readOnly}
      saving={save.isPending}
    >
      <div
        data-settings-span='full'
        className='flex flex-col gap-2 rounded-xl border bg-muted/30 p-3.5 text-xs sm:flex-row sm:items-center sm:justify-between'
      >
        <div className='space-y-1'>
          <div className='flex flex-wrap items-center gap-2'>
            <span className='font-medium text-muted-foreground'>
              {t('Effective storage')}
            </span>
            <Badge variant={effectiveProvider ? 'secondary' : 'outline'}>
              {effectiveProviderLabel}
            </Badge>
            {isFallbackActive && (
              <Badge variant='outline'>{t('Automatic fallback')}</Badge>
            )}
          </div>
          <p className='flex items-center gap-1.5 text-muted-foreground'>
            <FolderOpen className='size-3.5 shrink-0' />
            <span>{t('Configured local directory')}:</span>
            <code className='font-mono text-foreground'>
              {localDir || t('Not set')}
            </code>
          </p>
        </div>
      </div>

      <SwitchField
        control={form.control}
        name='enabled'
        label={t('Override object storage from console')}
        description={
          localDir
            ? t(
                'When off, the server automatically falls back to private local filesystem storage at the configured directory.'
              )
            : t(
                'When off, object storage is disabled and generated audio will not be uploaded.'
              )
        }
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
                onValueChange={handleProviderChange}
                disabled={readOnly}
              >
                <FormControl>
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                </FormControl>
                <SelectContent>
                  <SelectItem value='filesystem'>
                    {t('Local Filesystem')}
                  </SelectItem>
                  <SelectItem value='s3'>{t('S3-compatible')}</SelectItem>
                  <SelectItem value='ucloud_us3'>UCloud US3</SelectItem>
                  <SelectItem value='qiniu_kodo'>{t('Qiniu Kodo')}</SelectItem>
                </SelectContent>
              </Select>
            </FormItem>
          )}
        />

        {isFilesystem ? (
          <>
            <FormItem className='min-w-0' data-settings-span='full'>
              <FormLabel>{t('Local storage directory')}</FormLabel>
              <div className='flex gap-2'>
                <Input
                  value={localDir}
                  readOnly
                  disabled
                  placeholder={t('Set data.storage.local_dir in server config')}
                  className='font-mono text-xs md:text-xs'
                />
                {testButton}
              </div>
              <FormDescription>
                {localDir
                  ? t(
                      'Read-only server path from data.storage.local_dir. Objects map 1:1 to S3 keys under this directory.'
                    )
                  : t(
                      'Set data.storage.local_dir (or SUNO2API_STORAGE_LOCAL_DIR) on the server before enabling local filesystem storage.'
                    )}
              </FormDescription>
            </FormItem>

            <TextField
              key='publicEndpoint'
              control={form.control}
              name='publicEndpoint'
              label={t('Download domain')}
              placeholder='https://media.example.com'
              mono
              full
              hint={t(
                'Optional. Base URL for /media/ links. When empty, uses the configured site public URL, the request origin, or a same-origin relative path.'
              )}
            />

            <TextField
              control={form.control}
              name='keyPrefix'
              label={t('Key prefix')}
              placeholder='suno/'
              mono
              full
              hint={t(
                'Optional relative subdirectory inside the local storage directory. Must not be an absolute path or contain "..".'
              )}
            />

            <SwitchField
              control={form.control}
              name='publicRead'
              label={t('Public generated clips')}
              description={t(
                'Serve unsigned permanent /media/ URLs for published clips/ only. Uploaded files/ and voice samples always require signed URLs.'
              )}
            />

            <div
              data-settings-span='full'
              className='flex items-start gap-2 rounded-lg border border-sky-500/30 bg-sky-500/10 p-3 text-xs text-muted-foreground'
            >
              <Info className='mt-0.5 size-4 shrink-0 text-sky-600 dark:text-sky-400' />
              <p>
                {t(
                  'Switching storage providers does not migrate existing files automatically. Because local files map 1:1 to object keys, you can upgrade to S3 with aws s3 sync --exclude ".suno2api-tmp/*" or rclone sync before switching.'
                )}
              </p>
            </div>
          </>
        ) : (
          <>
            {isQiniu ? (
              <>
                <TextField
                  key='publicEndpoint'
                  control={form.control}
                  name='publicEndpoint'
                  label={t('Download domain')}
                  placeholder='https://files.example.com'
                  mono
                  full
                  hint={t(
                    'Required. Domain bound to the bucket for reads and signed download URLs.'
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
                    'Optional. Leave empty to resolve the regional upload host automatically.'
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
                      ? t('US3 bucket domain for server uploads and reads.')
                      : undefined
                  }
                  addon={testButton}
                />

                <TextField
                  key='publicEndpoint'
                  control={form.control}
                  name='publicEndpoint'
                  label={t('Public endpoint URL')}
                  placeholder='https://files.example.com'
                  mono
                  full
                  hint={t(
                    'Optional. Used when signing presigned download URLs for clients.'
                  )}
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
                        <SelectItem value='path'>path</SelectItem>
                        <SelectItem value='dns'>dns</SelectItem>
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

            <SwitchField
              control={form.control}
              name='publicRead'
              label={t('Public bucket')}
              description={t(
                'Serve unsigned permanent download URLs instead of expiring presigned links. Requires public read access on the bucket or download domain.'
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
          </>
        )}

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
                {isFilesystem
                  ? t('Read/write verified ({{ms}} ms)', {
                      ms: visibleTested.latencyMs,
                    })
                  : visibleTested.bucketExists
                    ? t('Connected · Bucket exists ({{ms}} ms)', {
                        ms: visibleTested.latencyMs,
                      })
                    : t('Connected · Bucket does not exist yet ({{ms}} ms)', {
                        ms: visibleTested.latencyMs,
                      })}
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
