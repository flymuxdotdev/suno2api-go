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
  enabled: true,
  provider: 's3',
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
  effectiveProvider: 's3',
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

  it('defaults to S3 and shows S3-specific options', async () => {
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
      provider: 'ucloud_us3',
      endpoint: 'https://example-bucket.internal-us-ca.ufileos.com',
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
      provider: 'qiniu_kodo',
      endpoint: '',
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

  it('tests connection after switching from S3 to Qiniu Kodo with an empty upload endpoint', async () => {
    const emptySettings: ObjectStorageSettings = {
      enabled: false,
      provider: 's3',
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
      effectiveProvider: '',
      localDir: '',
    }
    const screen = await render(
      withQueryClient(
        <ObjectStorageSettingsForm settings={emptySettings} readOnly={false} />
      )
    )

    await userEvent.click(screen.getByRole('combobox').first())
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
      provider: 'qiniu_kodo',
      endpoint: '',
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

  it('shows automatic local filesystem fallback status when console override is off', async () => {
    const fallbackSettings: ObjectStorageSettings = {
      ...BASE_SETTINGS,
      enabled: false,
      provider: 's3',
      effectiveProvider: 'filesystem',
      localDir: '/srv/suno2api/media',
    }
    const screen = await render(
      withQueryClient(
        <ObjectStorageSettingsForm
          settings={fallbackSettings}
          readOnly={false}
        />
      )
    )

    await expect.element(screen.getByText('Effective storage')).toBeVisible()
    await expect
      .element(screen.getByText('Local Filesystem', { exact: true }).first())
      .toBeVisible()
    await expect.element(screen.getByText('Automatic fallback')).toBeVisible()
    await expect.element(screen.getByText('/srv/suno2api/media')).toBeVisible()
  })

  it('hides cloud fields, tests read/write, and saves provider=filesystem', async () => {
    const localSettings: ObjectStorageSettings = {
      ...BASE_SETTINGS,
      enabled: true,
      provider: 'filesystem',
      endpoint: '',
      publicEndpoint: 'https://media.example.com',
      region: '',
      bucket: '',
      accessKey: '',
      secretKeySet: false,
      keyPrefix: 'prod',
      createBucket: false,
      publicRead: false,
      effectiveProvider: 'filesystem',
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
    await expect
      .element(screen.getByText('Access key'))
      .not.toBeInTheDocument()
    await expect
      .element(screen.getByText('Secret key'))
      .not.toBeInTheDocument()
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
      keyPrefix: 'prod',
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
        keyPrefix: 'prod',
        createBucket: false,
        publicRead: true,
      }
    )
  })

  it('disables Test read/write for filesystem when server localDir is empty', async () => {
    const unconfiguredLocal: ObjectStorageSettings = {
      ...BASE_SETTINGS,
      enabled: false,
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
      effectiveProvider: '',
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

  it('resets cloud fields and publicRead when switching from S3 to Local Filesystem, and vice versa', async () => {
    const publicS3: ObjectStorageSettings = {
      ...BASE_SETTINGS,
      enabled: true,
      provider: 's3',
      endpoint: 'https://s3.us-east-1.amazonaws.com',
      publicEndpoint: 'https://cdn.example.com',
      bucket: 'suno-media',
      accessKey: 'AKIA123',
      keyPrefix: 'cloud-prefix/',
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

    await expect.element(screen.getByLabelText('Download domain')).toHaveValue('')
    await expect.element(screen.getByLabelText('Key prefix')).toHaveValue('')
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
      enabled: true,
      provider: 'filesystem',
      endpoint: '',
      publicEndpoint: 'https://media.example.com',
      region: '',
      bucket: '',
      accessKey: '',
      secretKeySet: false,
      keyPrefix: 'local-sub',
      createBucket: false,
      publicRead: true,
      effectiveProvider: 'filesystem',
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

    // Editing keyPrefix immediately invalidates and hides the stale test result.
    const prefixInput = screen.getByLabelText('Key prefix')
    await userEvent.type(prefixInput, '2')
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
    await userEvent.click(
      screen.getByRole('option', { name: 'S3-compatible' })
    )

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
})
