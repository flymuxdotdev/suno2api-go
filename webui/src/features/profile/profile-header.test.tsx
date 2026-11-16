import { type MeOut } from '@/client/types.gen'
import { describe, expect, it } from 'vitest'
import { render } from 'vitest-browser-react'
import { ProfileHeader } from './profile-header'

function me(user: Partial<MeOut['user']> = {}): MeOut {
  return {
    user: {
      id: '00000000-0000-7000-8000-000000000001',
      email: 'ada@example.com',
      displayName: 'Ada',
      status: 'active',
      emailVerified: true,
      totpEnabled: false,
      lastLoginAt: null,
      createdAt: '2026-11-05T00:00:00Z',
      ...user,
    },
    roles: [
      { id: 'r1', code: 'super', name: 'Super Admin', isSuper: true },
      { id: 'r2', code: 'ops', name: 'Operator', isSuper: false },
    ],
    isSuper: true,
    permissions: [],
  }
}

describe('ProfileHeader', () => {
  it('shows the name, roles, email and account facts', async () => {
    const screen = await render(<ProfileHeader me={me()} />)

    await expect
      .element(screen.getByRole('heading', { level: 1, name: 'Ada' }))
      .toBeInTheDocument()
    await expect.element(screen.getByText('Super Admin')).toBeInTheDocument()
    await expect.element(screen.getByText('Operator')).toBeInTheDocument()
    await expect
      .element(screen.getByText('ada@example.com'))
      .toBeInTheDocument()
    await expect.element(screen.getByText('Verified')).toBeInTheDocument()
    // No sign-in recorded yet.
    await expect.element(screen.getByText('Never')).toBeInTheDocument()
  })

  it('does not repeat the email when it is also the name', async () => {
    const screen = await render(
      <ProfileHeader me={me({ displayName: '', emailVerified: false })} />
    )

    await expect
      .element(
        screen.getByRole('heading', { level: 1, name: 'ada@example.com' })
      )
      .toBeInTheDocument()
    expect(screen.getByText('ada@example.com').elements()).toHaveLength(1)
    await expect.element(screen.getByText('Unverified')).toBeInTheDocument()
  })
})
