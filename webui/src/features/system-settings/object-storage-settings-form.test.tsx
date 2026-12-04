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
    await expect.element(screen.getByText('Region')).not.toBeInTheDocument()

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
})
