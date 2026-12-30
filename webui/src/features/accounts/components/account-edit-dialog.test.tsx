import { QueryClient } from '@tanstack/react-query'
import '@/styles/index.css'
import { withQueryClient } from '@/test-utils/query'
import { describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { userEvent } from 'vitest/browser'
import type { SunoAccount } from '../data/types'
import { AccountEditDialog } from './account-edit-dialog'

vi.mock('@/features/groups/api', () => ({
  useGroupOptions: () => [],
}))

vi.mock('../api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../api')>()),
  useProxies: () => [],
}))

function makeV0Account(): SunoAccount {
  return {
    id: 'acc-v0-1',
    name: 'HUM Music Cloud',
    note: '',
    authType: 'v0',
    baseUrl: 'https://api.humdock.com',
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
    await userEvent.fill(apiKeyInput, 'sk-new-host-key')
    await expect.element(saveBtn).toBeEnabled()
  })
})
