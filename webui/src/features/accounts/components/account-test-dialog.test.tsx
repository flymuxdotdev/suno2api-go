import { QueryClient } from '@tanstack/react-query'
import { withQueryClient } from '@/test-utils/query'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { userEvent } from 'vitest/browser'
import type { AccountTestStreamEvent } from '../api'
import type { SunoAccount } from '../data/types'
import { AccountTestDialog } from './account-test-dialog'

const streamMock = vi.hoisted(() => vi.fn())

vi.mock('../api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../api')>()),
  streamAccountTestGenerate: streamMock,
}))

const account: SunoAccount = {
  id: 'acc_1',
  name: 'studio-1',
  note: '',
  authType: 'oauth',
  baseUrl: '',
  status: 'active',
  statusMessage: null,
  cooldownUntil: null,
  cooldownReason: null,
  tier: 'pro',
  billing: null,
  billingError: null,
  priority: 1,
  weight: 1,
  maxConcurrency: 5,
  activeTasks: 0,
  waitingTasks: 0,
  group: null,
  proxy: null,
  tokenExpiresAt: '2026-12-01T00:00:00Z',
  lastUsedAt: null,
  createdAt: '2026-11-01T00:00:00Z',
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

describe('AccountTestDialog', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('invalidates usage-logs and blocks unsafe songUrl links', async () => {
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    const invalidateSpy = vi.spyOn(qc, 'invalidateQueries')

    streamMock.mockImplementation(
      async (
        _input: unknown,
        onEvent: (ev: AccountTestStreamEvent) => void
      ) => {
        onEvent({
          stage: 'complete',
          message: 'Done',
          elapsedMs: 1200,
          requestId: 'req_1',
          error: '',
          clips: [
            {
              id: 'clip_bad',
              status: 'complete',
              title: 'Bad link',
              model: 'v6',
              style: '',
              lyrics: '',
              songUrl: 'javascript:alert(1)',
              audioUrl: '',
              coverImageUrl: '',
              duration: 30,
              error: '',
            },
            {
              id: 'clip_good',
              status: 'complete',
              title: 'Good link',
              model: 'v6',
              style: '',
              lyrics: '',
              songUrl: 'https://suno.com/song/clip_good',
              audioUrl: '',
              coverImageUrl: '',
              duration: 30,
              error: '',
            },
          ],
        })
      }
    )

    const screen = await render(
      withQueryClient(
        <AccountTestDialog
          account={account}
          model={{
            name: 'v6',
            mv: 'chirp-crow',
            label: 'Suno v6',
            description: '',
            isDefault: true,
          }}
          open
          onClose={vi.fn()}
        />,
        qc
      )
    )

    await userEvent.click(screen.getByRole('button', { name: 'Run test' }))

    await expect.element(screen.getByText('Bad link')).toBeInTheDocument()
    await expect.element(screen.getByText('Good link')).toBeInTheDocument()

    const links = screen.getByRole('link', { name: 'Open on Suno' })
    await expect
      .element(links)
      .toHaveAttribute('href', 'https://suno.com/song/clip_good')
    expect(links.elements()).toHaveLength(1)
    expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ['usage-logs'] })
  })
})
