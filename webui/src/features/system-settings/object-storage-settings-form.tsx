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

type StorageValues = {
  enabled: boolean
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

function toValues(s: ObjectStorageSettings): StorageValues {
  const lookup =
    s.bucketLookup === 'path' || s.bucketLookup === 'dns'
      ? s.bucketLookup
      : 'auto'
  return {
    enabled: s.enabled,
    endpoint: s.endpoint,
    publicEndpoint: s.publicEndpoint,
    region: s.region || 'us-east-1',
    bucket: s.bucket,
    accessKey: s.accessKey,
    secretKey: '',
    bucketLookup: lookup,
    keyPrefix: s.keyPrefix,
    createBucket: s.createBucket,
  }
}

function toBody(v: StorageValues): ObjectStorageSettingsWritable {
  return {
    enabled: v.enabled,
    endpoint: v.endpoint.trim(),
    publicEndpoint: v.publicEndpoint.trim(),
    region: v.region.trim() || 'us-east-1',
    bucket: v.bucket.trim(),
    accessKey: v.accessKey.trim(),
    secretKey: v.secretKey,
    bucketLookup: v.bucketLookup,
    keyPrefix: v.keyPrefix.trim(),
    createBucket: v.createBucket,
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

  const [endpoint, bucket, accessKey, secretKey] = useWatch({
    control: form.control,
    name: ['endpoint', 'bucket', 'accessKey', 'secretKey'],
  })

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
      (secretKey.trim() || settings.secretKeySet)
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

      <SettingsGroup title={t('S3 endpoint')}>
        <TextField
          control={form.control}
          name='endpoint'
          label={t('Endpoint URL')}
          placeholder='https://s3.us-east-1.amazonaws.com'
          mono
          full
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
          hint={t(
            'Optional. Used when signing presigned download URLs for clients.'
          )}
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
          placeholder='us-east-1'
          mono
        />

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
                    settings.secretKeySet
                      ? t('Saved — leave empty to keep the stored secret')
                      : t('Enter the S3 secret key')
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
          name='createBucket'
          label={t('Create bucket if missing')}
          description={t(
            'Automatically create the target bucket on first use when it does not exist.'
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
