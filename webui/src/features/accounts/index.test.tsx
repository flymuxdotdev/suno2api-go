import '@/styles/index.css'
import { withQueryClient } from '@/test-utils/query'
import { expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { AuthTypeBadge } from './components/account-bits'
import { Accounts } from './index'

vi.mock('@/components/layout/app-header', () => ({ AppHeader: () => null }))
vi.mock('@/features/groups/api', () => ({ useGroupOptions: () => [] }))
vi.mock('@/lib/session', () => ({
  useCan: () => (permission: string) => permission === 'account:create',
}))
vi.mock('@tanstack/react-router', async (original) => ({
  ...(await original<typeof import('@tanstack/react-router')>()),
  getRouteApi: () => ({ useSearch: () => ({}), useNavigate: () => vi.fn() }),
}))
vi.mock('./api', async (original) => ({
  ...(await original<typeof import('./api')>()),
  useAccountPool: () => ({ data: { accounts: [] }, isPending: false }),
  useProxies: () => [],
}))

it('prioritizes OAuth and opens a blank API Key account from the secondary action', async () => {
  const screen = await render(withQueryClient(<Accounts />))
  const oauth = screen.getByRole('button', { name: 'Import OAuth account' })
  const apiKeyAccount = screen.getByRole('button', {
    name: 'Add API Key account',
  })
  await expect.element(oauth).toHaveClass('bg-primary')
  await expect.element(apiKeyAccount).toHaveClass('border-border')
  expect(oauth.element().nextElementSibling).toBe(apiKeyAccount.element())
  await oauth.click()
  await expect
    .element(
      screen.getByRole('tab', { name: 'OAuth Account Suno web Cookie session' })
    )
    .toHaveAttribute('aria-selected', 'true')
  await screen.getByRole('button', { name: 'Cancel' }).click()
  await apiKeyAccount.click()
  await expect
    .element(
      screen.getByRole('tab', { name: 'API Key Account Suno2API compatible' })
    )
    .toHaveAttribute('aria-selected', 'true')
  for (const label of [/Name \(for display\)/, /Base URL/, /^API Key\s*\*?$/])
    await expect.element(screen.getByLabelText(label)).toHaveValue('')
})

it('uses the same account names in the type filter and badges', async () => {
  const screen = await render(
    withQueryClient(
      <>
        <Accounts />
        <AuthTypeBadge type='oauth' />
        <AuthTypeBadge type='v0' />
      </>
    )
  )
  const labels = ['OAuth Account', 'API Key Account']
  for (const label of labels) {
    await expect.element(screen.getByText(label, { exact: true })).toBeVisible()
  }
  await screen.getByRole('combobox', { name: 'Type', exact: true }).click()
  for (const label of labels) {
    await expect
      .element(screen.getByRole('option', { name: label, exact: true }))
      .toBeVisible()
  }
})
