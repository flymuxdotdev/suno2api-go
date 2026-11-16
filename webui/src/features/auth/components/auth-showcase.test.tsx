import { describe, expect, it } from 'vitest'
import { render } from 'vitest-browser-react'
import { AuthShowcase } from './auth-showcase'

describe('AuthShowcase', () => {
  it('renders the headline, redemption card and quote', async () => {
    const screen = await render(<AuthShowcase />)

    await expect
      .element(screen.getByText('Every AI subscription, one workbench.'))
      .toBeInTheDocument()
    await expect
      .element(screen.getByText('Redemptions · this week'))
      .toBeInTheDocument()
    await expect.element(screen.getByText('Claude Pro')).toBeInTheDocument()
    await expect.element(screen.getByText('41%')).toBeInTheDocument()
    await expect
      .element(screen.getByText('AI operations lead'))
      .toBeInTheDocument()
  })
})
