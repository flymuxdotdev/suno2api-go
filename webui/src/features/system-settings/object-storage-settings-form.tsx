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
import { AlertCircle, CheckCircle2, Info, Loader2, PlugZap } from 'lucide-react'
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

type StorageProvider =
  | 'filesystem'
  | 's3'
  | 'cloudflare_r2'
  | 'ucloud_us3'
  | 'qiniu_kodo'

type StorageValues = ObjectStorageSettingsWritable & {
  provider: StorageProvider
  draftCloudProvider: string
  localPublicEndpoint: string
  localPublicRead: boolean
}

type TestedSnapshot = {
  snapshotKey: string
  result: ObjectStorageTestResult
}

const R2_LABEL_RE = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/
const R2_HOST_RE =
  /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)?\.r2\.cloudflarestorage\.com$/

function normalizeEndpoint(raw: string, provider: string) {
  const trimmed = raw.trim().replace(/\/+$/, '').toLowerCase()
  if (provider === 'cloudflare_r2' && trimmed && !trimmed.includes('://')) {
    if (R2_LABEL_RE.test(trimmed))
      return `https://${trimmed}.r2.cloudflarestorage.com`
    if (R2_HOST_RE.test(trimmed)) return `https://${trimmed}`
  }
  return trimmed
}

function toProvider(raw: string): StorageProvider {
  if (
    raw === 'filesystem' ||
    raw === 'cloudflare_r2' ||
    raw === 'ucloud_us3' ||
    raw === 'qiniu_kodo'
  )
    return raw
  return 's3'
}

function toValues(
  s: ObjectStorageSettings,
  provider = toProvider(s.provider)
): StorageValues {
  const draftCloudProvider =
    provider === 'filesystem' ? s.cloudProvider : provider
  const saved = draftCloudProvider === s.cloudProvider
  const isS3 = draftCloudProvider === 's3'
  const isR2 = draftCloudProvider === 'cloudflare_r2'
  return {
    provider,
    draftCloudProvider,
    localPublicEndpoint: s.localPublicEndpoint,
    localPublicRead: s.localPublicRead,
    endpoint: saved ? s.endpoint : '',
    publicEndpoint: saved ? s.cloudPublicEndpoint : '',
    region: isS3 ? (saved && s.region) || 'us-east-1' : isR2 ? 'auto' : '',
    bucket: saved ? s.bucket : '',
    accessKey: saved ? s.accessKey : '',
    secretKey: '',
    bucketLookup: isS3
      ? (saved && s.bucketLookup) || 'auto'
      : isR2
        ? 'path'
        : 'dns',
    keyPrefix: saved ? s.keyPrefix : '',
    createBucket: isS3 ? saved && s.createBucket : false,
    publicRead: saved && s.cloudPublicRead,
  }
}

function toBody(v: StorageValues): ObjectStorageSettingsWritable {
  const isFilesystem = v.provider === 'filesystem'
  const isS3 = v.provider === 's3'
  const isR2 = v.provider === 'cloudflare_r2'
  if (isFilesystem) {
    return {
      provider: v.provider,
      endpoint: '',
      publicEndpoint: v.localPublicEndpoint.trim(),
      region: '',
      bucket: '',
      accessKey: '',
      secretKey: '',
      bucketLookup: 'auto',
      keyPrefix: '',
      createBucket: false,
      publicRead: v.localPublicRead,
    }
  }
  return {
    provider: v.provider,
    endpoint: v.endpoint.trim(),
    publicEndpoint: v.publicEndpoint.trim(),
    // Cloudflare R2 locks region=auto and bucketLookup=path;
    // UCloud US3 and Qiniu Kodo take no S3 region.
    region: isS3 ? v.region.trim() || 'us-east-1' : isR2 ? 'auto' : '',
    bucket: v.bucket.trim(),
    accessKey: v.accessKey.trim(),
    secretKey: v.secretKey,
    bucketLookup: isS3 ? v.bucketLookup : isR2 ? 'path' : 'dns',
    keyPrefix: v.keyPrefix.trim(),
    createBucket: isS3 ? v.createBucket : false,
    publicRead: v.publicRead,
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
  const defaults = toValues(settings)
  const form = useForm<StorageValues>({ values: defaults })
  const [tested, setTested] = useState<TestedSnapshot | null>(null)
  const currentValues = { ...defaults, ...useWatch({ control: form.control }) }
  const { provider, endpoint, publicEndpoint, bucket, accessKey, secretKey } =
    currentValues

  const isFilesystem = provider === 'filesystem'
  const isS3 = provider === 's3'
  const isR2 = provider === 'cloudflare_r2'
  const isUCloud = provider === 'ucloud_us3'
  const isQiniu = provider === 'qiniu_kodo'
  const targetChanged =
    provider !== settings.cloudProvider ||
    normalizeEndpoint(endpoint, provider) !==
      normalizeEndpoint(settings.endpoint, settings.cloudProvider) ||
    accessKey.trim() !== settings.accessKey.trim() ||
    (isQiniu &&
      normalizeEndpoint(publicEndpoint, provider) !==
        normalizeEndpoint(settings.cloudPublicEndpoint, settings.cloudProvider))

  const visibleTested =
    tested?.snapshotKey === JSON.stringify(toBody(currentValues))
      ? tested.result
      : null

  const save = useMutation({
    ...updateObjectStorageSettingsMutation(),
    onSuccess: async (saved) => {
      form.reset(toValues(saved))
      setTested(null)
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
      setTested({ snapshotKey: JSON.stringify(variables.body), result })
    },
  })

  const localDir = settings.localDir.trim()
  const activeLabel = (() => {
    switch (settings.provider) {
      case 'filesystem':
        return t('Local Filesystem')
      case 's3':
        return t('S3-compatible')
      case 'cloudflare_r2':
        return 'Cloudflare R2'
      case 'ucloud_us3':
        return 'UCloud US3'
      case 'qiniu_kodo':
        return t('Qiniu Kodo')
      default:
        return t('Storage is not configured. Select a cloud provider.')
    }
  })()

  const canTest = isFilesystem
    ? Boolean(localDir)
    : Boolean(
        (isQiniu ? publicEndpoint.trim() : endpoint.trim()) &&
        (!isR2 || !currentValues.publicRead || publicEndpoint.trim()) &&
        bucket.trim() &&
        accessKey.trim() &&
        (secretKey.trim() || (settings.secretKeySet && !targetChanged))
      )

  const handleProviderChange = (next: string) => {
    const nextProvider = toProvider(next)
    if (
      nextProvider === 'filesystem' ||
      nextProvider === currentValues.draftCloudProvider
    ) {
      form.setValue('provider', nextProvider, { shouldDirty: true })
    } else {
      const { localPublicEndpoint, localPublicRead } = currentValues
      form.reset(
        {
          ...toValues(settings, nextProvider),
          localPublicEndpoint,
          localPublicRead,
        },
        { keepDefaultValues: true }
      )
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
        className='flex flex-wrap items-center gap-2 text-sm text-muted-foreground'
      >
        {settings.provider ? (
          <>
            {t('Active storage')}
            <Badge variant='secondary'>{activeLabel}</Badge>
          </>
        ) : (
          activeLabel
        )}
      </div>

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
                  <SelectItem value='filesystem' disabled={!localDir}>
                    {t('Local Filesystem')}
                  </SelectItem>
                  <SelectItem value='s3'>{t('S3-compatible')}</SelectItem>
                  <SelectItem value='cloudflare_r2'>Cloudflare R2</SelectItem>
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
              key='localPublicEndpoint'
              control={form.control}
              name='localPublicEndpoint'
              label={t('Download domain')}
              placeholder='https://media.example.com'
              mono
              full
              hint={t(
                'Leave blank to generate absolute media URLs using the site’s public base URL or the current request origin. This works locally, on a LAN, in Docker, and behind a reverse proxy.'
              )}
            />

            <SwitchField
              control={form.control}
              name='localPublicRead'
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
            {isR2 ? (
              <TextField
                key='endpoint'
                control={form.control}
                name='endpoint'
                label={t('Account ID or R2 endpoint')}
                placeholder='0123456789abcdef0123456789abcdef'
                mono
                full
                hint={t(
                  'Enter your Cloudflare Account ID (auto-expanded to https://<account_id>.r2.cloudflarestorage.com) or a full jurisdictional endpoint such as https://<account_id>.eu.r2.cloudflarestorage.com.'
                )}
                addon={testButton}
              />
            ) : isQiniu ? (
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
              label={isR2 ? t('Access key ID') : t('Access key')}
              placeholder={isUCloud ? 'TOKEN_...' : undefined}
              mono
            />

            <FormField
              control={form.control}
              name='secretKey'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>
                    {isR2 ? t('Secret access key') : t('Secret key')}
                  </FormLabel>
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
              description={
                isR2
                  ? t(
                      'Serve unsigned permanent download URLs from your public domain instead of expiring presigned links. When disabled, private downloads always use presigned URLs signed against the R2 S3 API endpoint.'
                    )
                  : t(
                      'Serve unsigned permanent download URLs instead of expiring presigned links. Requires public read access on the bucket or download domain.'
                    )
              }
            />

            {isR2 && (
              <TextField
                key='publicEndpoint'
                control={form.control}
                name='publicEndpoint'
                label={t('Public domain / r2.dev URL')}
                placeholder='https://pub-xxxx.r2.dev'
                mono
                full
                hint={
                  currentValues.publicRead
                    ? t(
                        'Required. Enter your https:// r2.dev URL or R2 custom domain when Public bucket is enabled.'
                      )
                    : t(
                        'Optional in private mode. Private downloads always use presigned URLs signed against the R2 S3 API endpoint, never this domain.'
                      )
                }
              />
            )}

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
