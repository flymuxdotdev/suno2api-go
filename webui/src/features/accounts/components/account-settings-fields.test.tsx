import { useState } from 'react'
import { QueryClient } from '@tanstack/react-query'
import { withQueryClient } from '@/test-utils/query'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { userEvent } from 'vitest/browser'
import { useProxies as useManagedProxies } from '@/features/proxies/api'
import { type AccountSettings, DIRECT, NO_GROUP } from '../lib/settings'
import { AccountSettingsFields } from './account-settings-fields'

const sdk = vi.hoisted(() => ({
  listSunoGroups: vi.fn(),
  listSunoProxies: vi.fn(),
}))

vi.mock('@/client/sdk.gen', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/client/sdk.gen')>()),
  ...sdk,
}))

vi.mock('@/lib/session', () => ({
  useCan: () => () => true,
}))

function ProxiesListProbe() {
  const { data } = useManagedProxies()
  return (
    <div data-testid='proxies-loaded'>
      {data?.map((p) => p.name).join(',') ?? ''}
    </div>
  )
}

function SettingsHarness({
  onChange,
}: {
  onChange: (next: AccountSettings) => void
}) {
  const [value, setValue] = useState<AccountSettings>({
    groupId: NO_GROUP,
    weight: '1',
    maxConcurrency: '5',
    proxyId: DIRECT,
  })
  return (
    <AccountSettingsFields
      idPrefix='edit'
      value={value}
      onChange={(next) => {
        setValue(next)
        onChange(next)
      }}
    />
  )
}

describe('AccountSettingsFields', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    sdk.listSunoGroups.mockResolvedValue({
      data: { groups: [], ungroupedWaitingTasks: 0 },
    })
    sdk.listSunoProxies.mockResolvedValue({
      data: {
        proxies: [
          {
            id: 'proxy-1',
            name: 'US Residential',
            protocol: 'socks5',
            host: '198.51.100.10',
            port: 1080,
            username: '',
            hasAuth: false,
            status: 'active',
            check: null,
            accountCount: 1,
            hasMaxAccounts: false,
            maxAccounts: 0,
            expiresAt: null,
            fallback: 'none',
            backupProxyId: '',
            upstreamProxyId: '',
            note: '',
            createdAt: '2026-01-01T00:00:00Z',
            display: 'socks5://198.51.100.10:1080',
          },
        ],
      },
    })
  })

  it('shares the proxies query cache with the proxies page without losing display', async () => {
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    const onChange = vi.fn()

    // 1. Visit the Proxies page first, warming the shared ['proxies'] cache.
    const proxiesScreen = await render(
      withQueryClient(<ProxiesListProbe />, queryClient)
    )
    await expect
      .element(proxiesScreen.getByTestId('proxies-loaded'))
      .toHaveTextContent('US Residential')
    await proxiesScreen.unmount()

    // 2. Render the account settings proxy picker against the same cache.
    const screen = await render(
      withQueryClient(<SettingsHarness onChange={onChange} />, queryClient)
    )
    const trigger = screen.getByRole('combobox', { name: 'Proxy' })
    await userEvent.click(trigger)

    await userEvent.fill(
      screen.getByPlaceholder('Search address or name'),
      'US Residential'
    )
    const option = screen.getByRole('option', {
      name: 'socks5://198.51.100.10:1080',
    })
    await expect.element(option).toBeVisible()
    await userEvent.click(option)

    expect(onChange).toHaveBeenLastCalledWith(
      expect.objectContaining({ proxyId: 'proxy-1' })
    )
    await expect
      .element(trigger)
      .toHaveTextContent('socks5://198.51.100.10:1080')
  })
})
