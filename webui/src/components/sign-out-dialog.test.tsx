import { withQueryClient } from '@/test-utils/query'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { userEvent } from 'vitest/browser'
import { SignOutDialog } from './sign-out-dialog'

const navigate = vi.fn()
const logout = vi.hoisted(() => vi.fn())

vi.mock('@/client/sdk.gen', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/client/sdk.gen')>()),
  logout,
}))

vi.mock('@tanstack/react-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@tanstack/react-router')>()
  return {
    ...actual,
    useNavigate: () => navigate,
  }
})

describe('SignOutDialog', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    logout.mockResolvedValue({ data: undefined })
  })

  it('calls logout and navigates to sign-in', async () => {
    const onOpenChange = vi.fn()
    const { getByRole } = await render(
      withQueryClient(<SignOutDialog open onOpenChange={onOpenChange} />)
    )

    await userEvent.click(getByRole('button', { name: /^Sign out$/i }))

    await vi.waitFor(() =>
      expect(navigate).toHaveBeenCalledWith({ to: '/sign-in', replace: true })
    )
    expect(logout).toHaveBeenCalledOnce()
    expect(onOpenChange).toHaveBeenCalledWith(false)
  })

  it('still signs out locally when the logout request fails', async () => {
    logout.mockRejectedValue(new Error('offline'))
    const { getByRole } = await render(
      withQueryClient(<SignOutDialog open onOpenChange={vi.fn()} />)
    )

    await userEvent.click(getByRole('button', { name: /^Sign out$/i }))

    await vi.waitFor(() =>
      expect(navigate).toHaveBeenCalledWith({ to: '/sign-in', replace: true })
    )
  })

  it('does not sign out when Cancel is clicked', async () => {
    const { getByRole } = await render(
      withQueryClient(<SignOutDialog open onOpenChange={vi.fn()} />)
    )

    await userEvent.click(getByRole('button', { name: /^Cancel$/i }))

    expect(logout).not.toHaveBeenCalled()
    expect(navigate).not.toHaveBeenCalled()
  })
})
