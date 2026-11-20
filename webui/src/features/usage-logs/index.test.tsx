import { withQueryClient } from '@/test-utils/query'
import { describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { userEvent } from 'vitest/browser'
import { UsageLogs } from '.'

// The header needs the app shell (sidebar); the page is what is tested.
vi.mock('@/components/layout/app-header', () => ({ AppHeader: () => null }))

describe('UsageLogs', () => {
  it('opens a call with its attempt trail', async () => {
    const screen = await render(withQueryClient(<UsageLogs />))
    await userEvent.click(screen.getByRole('button', { name: 'Failover only' }))

    const row = screen.getByRole('row', { name: /Open call/ }).first()
    await expect.element(row).toBeInTheDocument()
    await userEvent.click(row)

    await expect
      .element(
        screen.getByRole('heading', { name: /moved to another account/ })
      )
      .toBeInTheDocument()
    await expect.element(screen.getByText('#2')).toBeInTheDocument()
  })
})
