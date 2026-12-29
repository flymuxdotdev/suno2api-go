import type { ObjectStorageSettings } from '@/client/types.gen'
import { withQueryClient } from '@/test-utils/query'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { userEvent } from 'vitest/browser'
import { ObjectStorageSettingsForm } from './object-storage-settings-form'

const sdk = vi.hoisted(() => ({
  updateObjectStorageSettings: vi.fn(),
  testObjectStorageSettings: vi.fn(),
}))

vi.mock('@/client/sdk.gen', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/client/sdk.gen')>()),
  ...sdk,
}))

const BASE_SETTINGS: ObjectStorageSettings = {
  provider: 's3',
  localPublicEndpoint: '',
  localPublicRead: false,
  cloudPublicEndpoint: '',
  cloudPublicRead: false,
  endpoint: 'https://s3.us-east-1.amazonaws.com',
  publicEndpoint: '',
  region: 'us-east-1',
  bucket: 'suno-media',
  accessKey: 'AKIA123',
  secretKeySet: true,
  bucketLookup: 'auto',
  keyPrefix: 'suno/',
  createBucket: true,
  publicRead: false,
  cloudProvider: 's3',
  localDir: './data/media',
}

describe('ObjectStorageSettingsForm', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    sdk.updateObjectStorageSettings.mockResolvedValue({ data: BASE_SETTINGS })
    sdk.testObjectStorageSettings.mockResolvedValue({
      data: { ok: true, bucketExists: true, latencyMs: 42, error: '' },
    })
  })

  it('loads the saved S3 configuration and shows S3-specific options', async () => {
    const screen = await render(
      withQueryClient(
        <ObjectStorageSettingsForm settings={BASE_SETTINGS} readOnly={false} />
      )
    )

    await expect.element(screen.getByText('Bucket lookup')).toBeVisible()
    await expect
      .element(screen.getByText('Create bucket if missing'))
      .toBeVisible()
  })

  it('hides S3-only fields, region included, and submits provider=ucloud_us3 when configured for UCloud US3', async () => {
    const ucloudSettings = {
      ...BASE_SETTINGS,
      cloudProvider: 'ucloud_us3',
      provider: 'ucloud_us3',
      endpoint: 'https://example-bucket.internal-us-ca.ufileos.com',
      cloudPublicEndpoint: 'https://cdn.example.com',
      publicEndpoint: 'https://cdn.example.com',
      region: 'us-ca',
      bucket: 'example-bucket',
      createBucket: false,
    }
    const screen = await render(
      withQueryClient(
        <ObjectStorageSettingsForm settings={ucloudSettings} readOnly={false} />
      )
    )

    await expect
      .element(screen.getByText('Bucket lookup'))
      .not.toBeInTheDocument()
    await expect
      .element(screen.getByText('Create bucket if missing'))
      .not.toBeInTheDocument()
    // UCloud US3 takes no region: the stored one is dropped on save.
    await expect
      .element(screen.getByText('Region', { exact: true }))
      .not.toBeInTheDocument()

    const prefixInput = screen.getByLabelText('Key prefix')
    await userEvent.clear(prefixInput)
    await userEvent.type(prefixInput, 'prod/')

    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))
    await vi.waitFor(() =>
      expect(sdk.updateObjectStorageSettings).toHaveBeenCalledOnce()
    )
    expect(sdk.updateObjectStorageSettings.mock.calls[0][0].body).toMatchObject(
      {
        provider: 'ucloud_us3',
        endpoint: 'https://example-bucket.internal-us-ca.ufileos.com',
        publicEndpoint: 'https://cdn.example.com',
        region: '',
        bucket: 'example-bucket',
        keyPrefix: 'prod/',
        createBucket: false,
      }
    )
  })

  it('hides S3-only fields and allows empty upload endpoint when configured for Qiniu Kodo', async () => {
    const qiniuSettings = {
      ...BASE_SETTINGS,
      cloudProvider: 'qiniu_kodo',
      provider: 'qiniu_kodo',
      endpoint: '',
      cloudPublicEndpoint: 'https://cdn.qiniu-example.com',
      publicEndpoint: 'https://cdn.qiniu-example.com',
      region: '',
      bucket: 'qiniu-bucket',
      createBucket: false,
    }
    const screen = await render(
      withQueryClient(
        <ObjectStorageSettingsForm settings={qiniuSettings} readOnly={false} />
      )
    )

    await expect
      .element(screen.getByText('Bucket lookup'))
      .not.toBeInTheDocument()
    await expect
      .element(screen.getByText('Create bucket if missing'))
      .not.toBeInTheDocument()
    await expect
      .element(screen.getByText('Region', { exact: true }))
      .not.toBeInTheDocument()
    await expect
      .element(screen.getByText('Download domain', { exact: true }))
      .toBeVisible()
    await expect.element(screen.getByText('Upload endpoint URL')).toBeVisible()

    const testBtn = screen.getByRole('button', { name: 'Test connection' })
    await expect.element(testBtn).toBeEnabled()
    await userEvent.click(testBtn)
    await vi.waitFor(() =>
      expect(sdk.testObjectStorageSettings).toHaveBeenCalledOnce()
    )
    expect(sdk.testObjectStorageSettings.mock.calls[0][0].body).toMatchObject({
      provider: 'qiniu_kodo',
      endpoint: '',
      publicEndpoint: 'https://cdn.qiniu-example.com',
      region: '',
      bucket: 'qiniu-bucket',
      createBucket: false,
    })

    // Changing Qiniu download domain requires re-entering secretKey before testing.
    const cdnInput = screen.getByLabelText('Download domain')
    await userEvent.clear(cdnInput)
    await userEvent.type(cdnInput, 'https://cdn2.qiniu-example.com')
    await expect.element(testBtn).toBeDisabled()
    const secretInput = screen.getByPlaceholder('Enter the secret key')
    await userEvent.type(secretInput, 'new-qiniu-secret')
    await expect.element(testBtn).toBeEnabled()
  })

  it('clears the previous endpoints when switching from S3 to Qiniu Kodo', async () => {
    const screen = await render(
      withQueryClient(
        <ObjectStorageSettingsForm
          settings={{
            ...BASE_SETTINGS,
            cloudPublicEndpoint: 'https://s3-public.example.com',
            publicEndpoint: 'https://s3-public.example.com',
          }}
          readOnly={false}
        />
      )
    )

    await userEvent.click(screen.getByRole('combobox').first())
    await userEvent.click(screen.getByRole('option', { name: 'Qiniu Kodo' }))

    const uploadInput = screen.getByLabelText('Upload endpoint URL')
    await expect.element(uploadInput).toHaveValue('')
    const downloadInput = screen.getByLabelText('Download domain')
    await expect.element(downloadInput).toHaveValue('')
  })

  it('disables local storage without a directory and tests a new Qiniu connection with an empty upload endpoint', async () => {
    const emptySettings: ObjectStorageSettings = {
      ...BASE_SETTINGS,
      provider: '',
      endpoint: '',
      publicEndpoint: '',
      region: 'us-east-1',
      bucket: '',
      accessKey: '',
      secretKeySet: false,
      bucketLookup: 'auto',
      keyPrefix: '',
      createBucket: false,
      publicRead: false,
      cloudProvider: '',
      localDir: '',
    }
    const screen = await render(
      withQueryClient(
        <ObjectStorageSettingsForm settings={emptySettings} readOnly={false} />
      )
    )

    await expect
      .element(
        screen.getByText('Storage is not configured. Select a cloud provider.')
      )
      .toBeVisible()
    await userEvent.click(screen.getByRole('combobox').first())
    await expect
      .element(screen.getByRole('option', { name: 'Local Filesystem' }))
      .toHaveAttribute('aria-disabled', 'true')
    await userEvent.click(screen.getByRole('option', { name: 'Qiniu Kodo' }))

    await userEvent.type(
      screen.getByLabelText('Download domain'),
      'https://cdn.qiniu-example.com'
    )
    await userEvent.type(
      screen.getByLabelText('Bucket', { exact: true }),
      'qiniu-bucket'
    )
    await userEvent.type(screen.getByLabelText('Access key'), 'qiniu-ak')
    await userEvent.type(
      screen.getByPlaceholder('Enter the secret key'),
      'qiniu-sk'
    )

    const testBtn = screen.getByRole('button', { name: 'Test connection' })
    await expect.element(testBtn).toBeEnabled()
    await userEvent.click(testBtn)

    await vi.waitFor(() =>
      expect(sdk.testObjectStorageSettings).toHaveBeenCalledOnce()
    )
    expect(sdk.testObjectStorageSettings.mock.calls[0][0].body).toMatchObject({
      provider: 'qiniu_kodo',
      endpoint: '',
      publicEndpoint: 'https://cdn.qiniu-example.com',
      region: '',
      bucket: 'qiniu-bucket',
      accessKey: 'qiniu-ak',
      secretKey: 'qiniu-sk',
      createBucket: false,
      publicRead: false,
    })
  })

  it('allows toggling Public bucket and testing without re-entering secretKey', async () => {
    const qiniuSettings: ObjectStorageSettings = {
      ...BASE_SETTINGS,
      cloudProvider: 'qiniu_kodo',
      provider: 'qiniu_kodo',
      endpoint: '',
      cloudPublicEndpoint: 'https://cdn.qiniu-example.com',
      publicEndpoint: 'https://cdn.qiniu-example.com',
      region: '',
      bucket: 'qiniu-bucket',
      createBucket: false,
      publicRead: false,
    }
    const screen = await render(
      withQueryClient(
        <ObjectStorageSettingsForm settings={qiniuSettings} readOnly={false} />
      )
    )

    await userEvent.click(screen.getByRole('switch', { name: 'Public bucket' }))
    const testBtn = screen.getByRole('button', { name: 'Test connection' })
    await expect.element(testBtn).toBeEnabled()
    await userEvent.click(testBtn)

    await vi.waitFor(() =>
      expect(sdk.testObjectStorageSettings).toHaveBeenCalledOnce()
    )
    expect(sdk.testObjectStorageSettings.mock.calls[0][0].body).toMatchObject({
      provider: 'qiniu_kodo',
      publicRead: true,
    })
  })

  it('restores saved Qiniu settings and reuses the secret after reloading on filesystem', async () => {
    const settings: ObjectStorageSettings = {
      ...BASE_SETTINGS,
      provider: 'filesystem',
      cloudProvider: 'qiniu_kodo',
      endpoint: '',
      publicEndpoint: 'https://local.example.com',
      localPublicEndpoint: 'https://local.example.com',
      cloudPublicEndpoint: 'https://cdn.qiniu-example.com',
      cloudPublicRead: true,
    }
    const screen = await render(
      withQueryClient(
        <ObjectStorageSettingsForm settings={settings} readOnly={false} />
      )
    )
    const selectQiniu = async () => {
      await userEvent.click(screen.getByRole('combobox').first())
      await userEvent.click(screen.getByRole('option', { name: 'Qiniu Kodo' }))
    }
    await selectQiniu()
    const domain = screen.getByLabelText('Download domain')
    const test = screen.getByRole('button', { name: 'Test connection' })
    await expect.element(domain).toHaveValue(settings.cloudPublicEndpoint)
    await expect
      .element(screen.getByRole('switch', { name: 'Public bucket' }))
      .toBeChecked()
    await expect.element(test).toBeEnabled()
    await userEvent.click(test)
    await vi.waitFor(() =>
      expect(sdk.testObjectStorageSettings).toHaveBeenCalledOnce()
    )
    expect(sdk.testObjectStorageSettings.mock.calls[0][0].body).toMatchObject({
      provider: 'qiniu_kodo',
      publicEndpoint: settings.cloudPublicEndpoint,
      publicRead: true,
      secretKey: '',
    })
    await userEvent.type(domain, '2')
    await expect.element(test).toBeDisabled()
    await userEvent.click(screen.getByRole('button', { name: 'Reset' }))
    await expect.element(domain).toHaveValue(settings.localPublicEndpoint)
    await expect
      .element(screen.getByRole('button', { name: 'Save changes' }))
      .toBeDisabled()
    await selectQiniu()
    await expect.element(domain).toHaveValue(settings.cloudPublicEndpoint)
    await expect.element(test).toBeEnabled()
  })

  it('prefills the saved local domain and public access when switching from cloud storage', async () => {
    const settings: ObjectStorageSettings = {
      ...BASE_SETTINGS,
      publicEndpoint: 'https://cdn.example.com',
      cloudPublicEndpoint: 'https://cdn.example.com',
      localPublicEndpoint: 'https://local.example.com',
      localPublicRead: true,
    }
    const screen = await render(
      withQueryClient(
        <ObjectStorageSettingsForm settings={settings} readOnly={false} />
      )
    )
    await userEvent.click(screen.getByRole('combobox').first())
    await userEvent.click(
      screen.getByRole('option', { name: 'Local Filesystem' })
    )
    await expect
      .element(screen.getByLabelText('Download domain'))
      .toHaveValue(settings.localPublicEndpoint)
    await expect
      .element(screen.getByRole('switch', { name: 'Public generated clips' }))
      .toBeChecked()
    await userEvent.click(
      screen.getByRole('button', { name: 'Test read/write' })
    )
    await vi.waitFor(() =>
      expect(sdk.testObjectStorageSettings).toHaveBeenCalledOnce()
    )
    expect(sdk.testObjectStorageSettings.mock.calls[0][0].body).toMatchObject({
      provider: 'filesystem',
      publicEndpoint: settings.localPublicEndpoint,
      publicRead: true,
      keyPrefix: '',
    })
  })

  it('restores saved S3 credentials and keeps local and cloud drafts separate', async () => {
    const screen = await render(
      withQueryClient(
        <ObjectStorageSettingsForm
          settings={{
            ...BASE_SETTINGS,
            provider: 'filesystem',
            localPublicEndpoint: 'https://local.example.com',
            publicEndpoint: 'https://local.example.com',
            localPublicRead: true,
            publicRead: true,
          }}
          readOnly={false}
        />
      )
    )
    const select = async (name: string) => {
      await userEvent.click(screen.getByRole('combobox').first())
      await userEvent.click(screen.getByRole('option', { name }))
    }
    await expect.element(screen.getByText('Active storage')).toBeVisible()
    await userEvent.type(screen.getByLabelText('Download domain'), '/media')
    await select('S3-compatible')
    await expect
      .element(screen.getByLabelText('Public endpoint URL'))
      .toHaveValue('')
    await expect
      .element(screen.getByRole('switch', { name: 'Public bucket' }))
      .not.toBeChecked()
    await userEvent.type(
      screen.getByLabelText('Public endpoint URL'),
      'https://cloud.example.com'
    )
    await select('Local Filesystem')
    await expect
      .element(screen.getByLabelText('Download domain'))
      .toHaveValue('https://local.example.com/media')
    await expect
      .element(screen.getByRole('switch', { name: 'Public generated clips' }))
      .toBeChecked()
    await select('S3-compatible')
    const test = screen.getByRole('button', { name: 'Test connection' })
    await userEvent.click(test)
    await vi.waitFor(() =>
      expect(sdk.testObjectStorageSettings).toHaveBeenCalledOnce()
    )
    expect(sdk.testObjectStorageSettings.mock.calls[0][0].body).toMatchObject({
      provider: 's3',
      endpoint: BASE_SETTINGS.endpoint,
      accessKey: BASE_SETTINGS.accessKey,
      secretKey: '',
      keyPrefix: 'suno/',
      publicRead: false,
      publicEndpoint: 'https://cloud.example.com',
    })
    await userEvent.type(screen.getByLabelText('Access key'), '2')
    await expect.element(test).toBeDisabled()
  })

  it('hides cloud fields, tests read/write, and saves provider=filesystem', async () => {
    const localSettings: ObjectStorageSettings = {
      ...BASE_SETTINGS,
      provider: 'filesystem',
      endpoint: '',
      localPublicEndpoint: 'https://media.example.com',
      publicEndpoint: 'https://media.example.com',
      region: '',
      bucket: '',
      accessKey: '',
      secretKeySet: false,
      keyPrefix: '',
      createBucket: false,
      publicRead: false,
      cloudProvider: '',
      localDir: './data/media',
    }
    const screen = await render(
      withQueryClient(
        <ObjectStorageSettingsForm settings={localSettings} readOnly={false} />
      )
    )

    await expect
      .element(screen.getByText('Endpoint URL'))
      .not.toBeInTheDocument()
    await expect
      .element(screen.getByText('Region', { exact: true }))
      .not.toBeInTheDocument()
    await expect
      .element(screen.getByText('Bucket', { exact: true }))
      .not.toBeInTheDocument()
    await expect
      .element(screen.getByText('Bucket lookup'))
      .not.toBeInTheDocument()
    await expect.element(screen.getByText('Access key')).not.toBeInTheDocument()
    await expect.element(screen.getByText('Secret key')).not.toBeInTheDocument()
    await expect
      .element(screen.getByText('Create bucket if missing'))
      .not.toBeInTheDocument()

    await expect
      .element(screen.getByText('Local storage directory', { exact: true }))
      .toBeVisible()
    await expect
      .element(screen.getByText('Public generated clips'))
      .toBeVisible()
    await expect
      .element(screen.getByText(/aws s3 sync --exclude "\.suno2api-tmp\/\*"/i))
      .toBeVisible()

    const testBtn = screen.getByRole('button', { name: 'Test read/write' })
    await expect.element(testBtn).toBeEnabled()
    await userEvent.click(testBtn)

    await vi.waitFor(() =>
      expect(sdk.testObjectStorageSettings).toHaveBeenCalledOnce()
    )
    expect(sdk.testObjectStorageSettings.mock.calls[0][0].body).toMatchObject({
      provider: 'filesystem',
      endpoint: '',
      publicEndpoint: 'https://media.example.com',
      region: '',
      bucket: '',
      accessKey: '',
      secretKey: '',
      keyPrefix: '',
      createBucket: false,
      publicRead: false,
    })
    await expect
      .element(screen.getByText('Read/write verified (42 ms)'))
      .toBeVisible()

    await userEvent.click(
      screen.getByRole('switch', { name: 'Public generated clips' })
    )
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))
    await vi.waitFor(() =>
      expect(sdk.updateObjectStorageSettings).toHaveBeenCalledOnce()
    )
    expect(sdk.updateObjectStorageSettings.mock.calls[0][0].body).toMatchObject(
      {
        provider: 'filesystem',
        endpoint: '',
        publicEndpoint: 'https://media.example.com',
        bucket: '',
        accessKey: '',
        secretKey: '',
        keyPrefix: '',
        createBucket: false,
        publicRead: true,
      }
    )
  })

  it('disables Test read/write for filesystem when server localDir is empty', async () => {
    const unconfiguredLocal: ObjectStorageSettings = {
      ...BASE_SETTINGS,
      provider: 'filesystem',
      endpoint: '',
      publicEndpoint: '',
      region: '',
      bucket: '',
      accessKey: '',
      secretKeySet: false,
      keyPrefix: '',
      createBucket: false,
      publicRead: false,
      cloudProvider: '',
      localDir: '',
    }
    const screen = await render(
      withQueryClient(
        <ObjectStorageSettingsForm
          settings={unconfiguredLocal}
          readOnly={false}
        />
      )
    )

    const testBtn = screen.getByRole('button', { name: 'Test read/write' })
    await expect.element(testBtn).toBeDisabled()
  })

  it('resets cloud fields and publicRead when switching from S3 to Local Filesystem, before saving', async () => {
    const publicS3: ObjectStorageSettings = {
      ...BASE_SETTINGS,
      provider: 's3',
      endpoint: 'https://s3.us-east-1.amazonaws.com',
      cloudPublicEndpoint: 'https://cdn.example.com',
      publicEndpoint: 'https://cdn.example.com',
      bucket: 'suno-media',
      accessKey: 'AKIA123',
      keyPrefix: 'cloud-prefix/',
      cloudPublicRead: true,
      publicRead: true,
      createBucket: true,
    }
    const screen = await render(
      withQueryClient(
        <ObjectStorageSettingsForm settings={publicS3} readOnly={false} />
      )
    )

    // Switch S3 -> Local Filesystem.
    await userEvent.click(screen.getByRole('combobox').first())
    await userEvent.click(
      screen.getByRole('option', { name: 'Local Filesystem' })
    )

    await expect
      .element(screen.getByLabelText('Download domain'))
      .toHaveValue('')
    await expect
      .element(screen.getByLabelText('Key prefix'))
      .not.toBeInTheDocument()
    await expect
      .element(screen.getByRole('switch', { name: 'Public generated clips' }))
      .not.toBeChecked()

    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))
    await vi.waitFor(() =>
      expect(sdk.updateObjectStorageSettings).toHaveBeenCalledOnce()
    )
    expect(sdk.updateObjectStorageSettings.mock.calls[0][0].body).toMatchObject(
      {
        provider: 'filesystem',
        endpoint: '',
        publicEndpoint: '',
        region: '',
        bucket: '',
        accessKey: '',
        secretKey: '',
        keyPrefix: '',
        createBucket: false,
        publicRead: false,
      }
    )
  })

  it('resets filesystem fields when switching from Local Filesystem to S3 and invalidates stale test results on edits', async () => {
    const publicLocal: ObjectStorageSettings = {
      ...BASE_SETTINGS,
      provider: 'filesystem',
      endpoint: '',
      localPublicEndpoint: 'https://media.example.com',
      publicEndpoint: 'https://media.example.com',
      region: '',
      bucket: '',
      accessKey: '',
      secretKeySet: false,
      keyPrefix: '',
      createBucket: false,
      localPublicRead: true,
      publicRead: true,
      cloudProvider: '',
      localDir: './data/media',
    }
    const screen = await render(
      withQueryClient(
        <ObjectStorageSettingsForm settings={publicLocal} readOnly={false} />
      )
    )

    // Run Test read/write and verify result appears.
    await userEvent.click(
      screen.getByRole('button', { name: 'Test read/write' })
    )
    await expect
      .element(screen.getByText('Read/write verified (42 ms)'))
      .toBeVisible()

    await userEvent.type(screen.getByLabelText('Download domain'), '2')
    await expect
      .element(screen.getByText('Read/write verified (42 ms)'))
      .not.toBeInTheDocument()

    // Re-test, then switch filesystem -> S3: fields reset and test result disappears.
    await userEvent.click(
      screen.getByRole('button', { name: 'Test read/write' })
    )
    await expect
      .element(screen.getByText('Read/write verified (42 ms)'))
      .toBeVisible()

    await userEvent.click(screen.getByRole('combobox').first())
    await userEvent.click(screen.getByRole('option', { name: 'S3-compatible' }))

    await expect
      .element(screen.getByText('Read/write verified (42 ms)'))
      .not.toBeInTheDocument()
    await expect
      .element(screen.getByLabelText('Public endpoint URL'))
      .toHaveValue('')
    await expect.element(screen.getByLabelText('Key prefix')).toHaveValue('')
    await expect
      .element(screen.getByRole('switch', { name: 'Public bucket' }))
      .not.toBeChecked()
  })

  it('configures, tests, and saves Cloudflare R2 with locked defaults and public-read domain requirement', async () => {
    const emptySettings: ObjectStorageSettings = {
      ...BASE_SETTINGS,
      provider: '',
      endpoint: '',
      publicEndpoint: '',
      region: 'us-east-1',
      bucket: '',
      accessKey: '',
      secretKeySet: false,
      bucketLookup: 'auto',
      keyPrefix: '',
      createBucket: false,
      publicRead: false,
      cloudProvider: '',
      localDir: './data/media',
    }
    const screen = await render(
      withQueryClient(
        <ObjectStorageSettingsForm settings={emptySettings} readOnly={false} />
      )
    )

    await userEvent.click(screen.getByRole('combobox').first())
    await userEvent.click(screen.getByRole('option', { name: 'Cloudflare R2' }))

    // S3-only fields are hidden for R2.
    await expect
      .element(screen.getByText('Region', { exact: true }))
      .not.toBeInTheDocument()
    await expect
      .element(screen.getByText('Bucket lookup'))
      .not.toBeInTheDocument()
    await expect
      .element(screen.getByText('Create bucket if missing'))
      .not.toBeInTheDocument()

    await userEvent.type(
      screen.getByLabelText('Account ID or R2 endpoint'),
      '0123456789abcdef0123456789abcdef'
    )
    await userEvent.type(
      screen.getByLabelText('Bucket', { exact: true }),
      'suno-r2'
    )
    await userEvent.type(screen.getByLabelText('Key prefix'), 'media/')
    await userEvent.type(screen.getByLabelText('Access key ID'), 'r2-ak')
    await userEvent.type(
      screen.getByPlaceholder('Enter the secret key'),
      'r2-sk'
    )

    // Private mode: Test connection works without a public domain.
    const testBtn = screen.getByRole('button', { name: 'Test connection' })
    await expect.element(testBtn).toBeEnabled()
    await userEvent.click(testBtn)
    await vi.waitFor(() =>
      expect(sdk.testObjectStorageSettings).toHaveBeenCalledOnce()
    )
    expect(sdk.testObjectStorageSettings.mock.calls[0][0].body).toMatchObject({
      provider: 'cloudflare_r2',
      endpoint: '0123456789abcdef0123456789abcdef',
      publicEndpoint: '',
      region: 'auto',
      bucket: 'suno-r2',
      accessKey: 'r2-ak',
      secretKey: 'r2-sk',
      bucketLookup: 'path',
      keyPrefix: 'media/',
      createBucket: false,
      publicRead: false,
    })

    // Enabling Public bucket requires Public domain / r2.dev URL before testing.
    await userEvent.click(screen.getByRole('switch', { name: 'Public bucket' }))
    await expect.element(testBtn).toBeDisabled()
    await userEvent.type(
      screen.getByLabelText('Public domain / r2.dev URL'),
      'https://pub-deadbeef.r2.dev'
    )
    await expect.element(testBtn).toBeEnabled()

    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))
    await vi.waitFor(() =>
      expect(sdk.updateObjectStorageSettings).toHaveBeenCalledOnce()
    )
    expect(sdk.updateObjectStorageSettings.mock.calls[0][0].body).toMatchObject(
      {
        provider: 'cloudflare_r2',
        endpoint: '0123456789abcdef0123456789abcdef',
        publicEndpoint: 'https://pub-deadbeef.r2.dev',
        region: 'auto',
        bucket: 'suno-r2',
        accessKey: 'r2-ak',
        secretKey: 'r2-sk',
        bucketLookup: 'path',
        keyPrefix: 'media/',
        createBucket: false,
        publicRead: true,
      }
    )
  })

  it('reuses saved Cloudflare R2 secret for equivalent Account ID and preserves settings across filesystem switches', async () => {
    const r2Settings: ObjectStorageSettings = {
      ...BASE_SETTINGS,
      provider: 'filesystem',
      cloudProvider: 'cloudflare_r2',
      endpoint:
        'https://0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com',
      publicEndpoint: 'https://local.example.com',
      localPublicEndpoint: 'https://local.example.com',
      cloudPublicEndpoint: 'https://pub-deadbeef.r2.dev',
      cloudPublicRead: false,
      region: 'auto',
      bucket: 'suno-r2',
      accessKey: 'r2-ak',
      secretKeySet: true,
      bucketLookup: 'path',
      keyPrefix: 'media/',
      createBucket: false,
      publicRead: false,
    }
    const screen = await render(
      withQueryClient(
        <ObjectStorageSettingsForm settings={r2Settings} readOnly={false} />
      )
    )

    await userEvent.click(screen.getByRole('combobox').first())
    await userEvent.click(screen.getByRole('option', { name: 'Cloudflare R2' }))

    const epInput = screen.getByLabelText('Account ID or R2 endpoint')
    const testBtn = screen.getByRole('button', { name: 'Test connection' })
    await expect.element(epInput).toHaveValue(r2Settings.endpoint)
    await expect.element(testBtn).toBeEnabled()

    // Entering the equivalent bare Account ID still matches the saved canonical URL.
    await userEvent.clear(epInput)
    await userEvent.type(epInput, '0123456789abcdef0123456789abcdef')
    await expect.element(testBtn).toBeEnabled()

    await userEvent.click(testBtn)
    await vi.waitFor(() =>
      expect(sdk.testObjectStorageSettings).toHaveBeenCalledOnce()
    )
    expect(sdk.testObjectStorageSettings.mock.calls[0][0].body).toMatchObject({
      provider: 'cloudflare_r2',
      endpoint: '0123456789abcdef0123456789abcdef',
      publicEndpoint: 'https://pub-deadbeef.r2.dev',
      region: 'auto',
      bucketLookup: 'path',
      createBucket: false,
      secretKey: '',
    })

    // Switching to a different Account ID requires re-entering the secret key.
    await userEvent.clear(epInput)
    await userEvent.type(epInput, 'fedcba9876543210fedcba9876543210')
    await expect.element(testBtn).toBeDisabled()
  })
})
