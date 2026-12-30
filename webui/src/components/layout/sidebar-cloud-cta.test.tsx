import { QueryClient } from '@tanstack/react-query'
import type { Me } from '@/client/types.gen'
import '@/styles/index.css'
import { withQueryClient } from '@/test-utils/query'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { page } from 'vitest/browser'
import { OFFICIAL_CLOUD_FALLBACK } from '@/config/sponsors'
import { meQueryOptions } from '@/lib/session'
import {
  Sidebar,
  SidebarFooter,
  SidebarProvider,
} from '@/components/ui/sidebar'
import type { AccountPool, SunoAccount } from '@/features/accounts/data/types'
import { SidebarCloudCta } from './sidebar-cloud-cta'

vi.mock('@tanstack/react-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@tanstack/react-router')>()
  return {
    ...actual,
    Link: ({
      children,
      to,
      search,
      ...rest
    }: React.AnchorHTMLAttributes<HTMLAnchorElement> & {
      children?: React.ReactNode
      to: string
      search?: Record<string, string>
    }) => {
      const qs = search ? '?' + new URLSearchParams(search).toString() : ''
      return (
        <a href={`${to}${qs}`} {...rest}>
          {children}
        </a>
      )
    },
  }
})

function makeMe(permissions: string[]): Me {
  return {
    user: {
      id: '00000000-0000-7000-8000-000000000001',
      email: 'ada@example.com',
      displayName: 'Ada',
      status: 'active',
      emailVerified: true,
      lastLoginAt: null,
      createdAt: '2026-11-05T00:00:00Z',
    },
    roles: [],
    isSuper: false,
    permissions,
  }
}

function makeAccount(
  authType: 'oauth' | 'v0',
  status: SunoAccount['status'] = 'active'
): SunoAccount {
  return {
    id: `acc-${authType}-${status}`,
    name: authType === 'v0' ? 'HUM Music Cloud' : 'studio-1',
    note: '',
    authType,
    baseUrl: authType === 'v0' ? OFFICIAL_CLOUD_FALLBACK.baseUrl : '',
    status,
    statusMessage: null,
    cooldownUntil: null,
    cooldownReason: null,
    tier: 'pro',
    billing: null,
    billingError: null,
    priority: 0,
    weight: 1,
    maxConcurrency: 5,
    activeTasks: 0,
    waitingTasks: 0,
    group: null,
    proxy: null,
    tokenExpiresAt: '2026-12-30T00:00:00Z',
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

async function renderCta(accounts: SunoAccount[], dark = false) {
  await page.viewport(1280, 800)
  document.documentElement.classList.toggle('dark', dark)
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  qc.setQueryData(
    meQueryOptions().queryKey,
    makeMe(['account:read', 'account:create'])
  )
  qc.setQueryData<AccountPool>(['accounts'], {
    accounts,
    poolWaitingTasks: 0,
    groupWaitingTasks: {},
  })
  return render(
    withQueryClient(
      <SidebarProvider defaultOpen>
        <Sidebar>
          <SidebarFooter className='px-3.5 pt-1 pb-3'>
            <SidebarCloudCta enabled />
          </SidebarFooter>
        </Sidebar>
      </SidebarProvider>,
      qc
    )
  )
}

describe('SidebarCloudCta', () => {
  afterEach(() => {
    document.documentElement.classList.remove('dark')
  })

  it('shows Quick start card when account pool is empty (light & dark, no overflow)', async () => {
    const screen = await renderCta([], false)
    await expect
      .element(screen.getByRole('link', { name: /Quick start · Managed Cloud/i }))
      .toHaveAttribute('href', '/accounts?add=v0&preset=hum-cloud')
    await expect
      .element(screen.getByRole('link', { name: /Get Key/i }))
      .toHaveAttribute('href', OFFICIAL_CLOUD_FALLBACK.registerUrl)

    const footer = document.querySelector('[data-sidebar="footer"]') as HTMLElement
    expect(footer.scrollWidth).toBeLessThanOrEqual(footer.clientWidth + 2)

    document.documentElement.classList.add('dark')
    expect(footer.scrollWidth).toBeLessThanOrEqual(footer.clientWidth + 2)
  })

  it('shows Add Cloud Upstream when only OAuth accounts exist', async () => {
    const screen = await renderCta([makeAccount('oauth')], true)
    await expect
      .element(screen.getByRole('link', { name: /Add Cloud Upstream/i }))
      .toHaveAttribute('href', '/accounts?add=v0&preset=hum-cloud')
  })

  it('collapses automatically once an active v0 upstream account is configured', async () => {
    await renderCta([makeAccount('oauth'), makeAccount('v0', 'active')], false)
    const footer = document.querySelector('[data-sidebar="footer"]') as HTMLElement
    expect(footer.textContent?.trim()).toBe('')
  })

  it('keeps showing Add Cloud Upstream when the only v0 upstream account is disabled', async () => {
    const screen = await renderCta(
      [makeAccount('oauth'), makeAccount('v0', 'disabled')],
      false
    )
    await expect
      .element(screen.getByRole('link', { name: /Add Cloud Upstream/i }))
      .toHaveAttribute('href', '/accounts?add=v0&preset=hum-cloud')
  })
})
