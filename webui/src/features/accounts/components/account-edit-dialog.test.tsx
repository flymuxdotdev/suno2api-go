import { QueryClient } from '@tanstack/react-query'
import '@/styles/index.css'
import { withQueryClient } from '@/test-utils/query'
import { describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { userEvent } from 'vitest/browser'
import type { SunoAccount } from '../data/types'
import { AccountEditDialog } from './account-edit-dialog'
import { AccountModelsDialog } from './account-models-dialog'
import { ReimportTokenDialog } from './reimport-token-dialog'

vi.mock('@/features/groups/api', () => ({
  useGroupOptions: () => [],
}))

const fetchSunoAccountModels = vi.hoisted(() => vi.fn())
const updateAccount = vi.hoisted(() => vi.fn())

vi.mock('@/client/sdk.gen', async (original) => ({
  ...(await original<typeof import('@/client/sdk.gen')>()),
  fetchSunoAccountModels,
}))
vi.mock('@/lib/session', () => ({ useCan: () => () => true }))

vi.mock('../api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../api')>()),
  useProxies: () => [],
  useUpdateAccount: () => ({ mutate: updateAccount }),
}))

function makeV0Account(): SunoAccount {
  return {
    id: 'acc-v0-1',
    name: 'My upstream',
    note: '',
    authType: 'v0',
    baseUrl: 'https://upstream.example.com',
    status: 'active',
    statusMessage: null,
    cooldownUntil: null,
    cooldownReason: null,
    tier: 'free',
    billing: null,
    billingError: null,
    priority: 0,
    weight: 1,
    maxConcurrency: 5,
    activeTasks: 0,
    waitingTasks: 0,
    group: null,
    proxy: null,
    tokenExpiresAt: '',
    lastUsedAt: null,
    createdAt: '2026-12-30T00:00:00Z',
    successCount: 0,
    failureCount: 0,
    refreshFailureCount: 0,
    position: 0,
    health: [],
    models: [],
    modelMapping: {},
    todayTasks: 0,
    rpm: 0,
  }
}

describe('AccountEditDialog (v0 API Key security)', () => {
  it('requires a new API key when changing Base URL so the old key cannot be sent to a new host', async () => {
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })

    const screen = await render(
      withQueryClient(
        <AccountEditDialog account={makeV0Account()} onClose={vi.fn()} />,
        qc
      )
    )

    const saveBtn = screen.getByRole('button', { name: /^Save$/i })
    await expect.element(saveBtn).toBeEnabled()

    const baseUrlInput = screen.getByLabelText(/Base URL/i)
    await userEvent.clear(baseUrlInput)
    await userEvent.fill(baseUrlInput, 'https://other.example.com')

    await expect.element(saveBtn).toBeDisabled()
    await expect
      .element(
        screen.getByText(/Enter a new API key when changing the Base URL\./i)
      )
      .toBeVisible()

    const apiKeyInput = screen.getByLabelText(/API Key/i)
    await userEvent.fill(apiKeyInput, 'sk invalid')
    await expect.element(apiKeyInput).toHaveAttribute('aria-invalid', 'true')
    await expect
      .element(screen.getByRole('alert'))
      .toHaveTextContent('API keys cannot contain spaces or line breaks.')
    await expect.element(saveBtn).toBeDisabled()
    await userEvent.fill(apiKeyInput, ' sk-new-host-key ')
    await expect.element(saveBtn).toBeEnabled()
  })
})

it('omits upstream documentation when replacing an existing API key', async () => {
  const screen = await render(
    withQueryClient(
      <ReimportTokenDialog open account={makeV0Account()} onClose={vi.fn()} />
    )
  )
  await expect
    .element(screen.getByLabelText(/Base URL/i))
    .toHaveValue('https://upstream.example.com')
  await expect
    .element(screen.getByRole('link', { name: 'Need a compatible upstream?' }))
    .not.toBeInTheDocument()
})

describe('v0 account model discovery', () => {
  const models = [
    {
      name: 'custom',
      mv: 'custom-mv',
      label: 'Upstream model',
      description: '',
      isDefault: false,
    },
  ]

  it('replaces the edit whitelist and keeps discovered options after clearing', async () => {
    const account = makeV0Account()
    const screen = await render(
      withQueryClient(<AccountEditDialog account={account} onClose={vi.fn()} />)
    )
    await screen.getByRole('button', { name: 'Fill preset models' }).click()
    fetchSunoAccountModels.mockResolvedValueOnce({ data: { models } })
    await screen.getByRole('button', { name: 'Fetch latest models' }).click()
    await expect
      .element(screen.getByTestId('edit-selected-model-custom-mv'))
      .toBeVisible()
    expect(fetchSunoAccountModels).toHaveBeenLastCalledWith(
      expect.objectContaining({ path: { id: account.id } })
    )
    await expect
      .element(screen.getByRole('dialog'))
      .toHaveTextContent('Selected 1 model')
    await screen.getByRole('button', { name: 'Clear all models' }).click()
    await screen.getByTestId('edit-models-select').click()
    await expect
      .element(screen.getByTestId('edit-option-custom-mv'))
      .toBeVisible()
  })

  it('previews fetched models and saves them only on Apply to account', async () => {
    const account = makeV0Account()
    fetchSunoAccountModels.mockResolvedValueOnce({ data: { models } })
    const screen = await render(
      withQueryClient(
        <AccountModelsDialog account={account} open onClose={vi.fn()} />
      )
    )
    await screen.getByRole('button', { name: 'Fetch latest models' }).click()
    await expect
      .element(screen.getByText('Upstream model', { exact: true }))
      .toBeVisible()
    await expect
      .element(screen.getByText('Fetched 1 model', { exact: true }))
      .toBeVisible()
    expect(updateAccount).not.toHaveBeenCalled()
    await screen.getByRole('button', { name: 'Apply to account' }).click()
    expect(updateAccount.mock.calls[0][0]).toMatchObject({
      id: account.id,
      patch: { models },
    })
  })
})
