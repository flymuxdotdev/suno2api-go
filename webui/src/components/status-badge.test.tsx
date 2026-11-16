import { describe, expect, it } from 'vitest'
import { render } from 'vitest-browser-react'
import { userEvent } from 'vitest/browser'
import { StatusBadge } from './status-badge'

describe('StatusBadge', () => {
  it('has no ⚠ without a detail', async () => {
    const screen = await render(<StatusBadge label='Available' />)

    await expect.element(screen.getByText('Available')).toBeVisible()
    expect(screen.getByRole('button').query()).toBeNull()
  })

  it('keeps the detail out of the row until the pointer is on the ⚠', async () => {
    const screen = await render(
      <StatusBadge
        label='Needs attention'
        detail='Proxy authentication failed'
      />
    )
    const detail = screen.getByText('Proxy authentication failed')
    await expect.element(detail).not.toBeInTheDocument()

    await userEvent.hover(
      screen.getByRole('button', { name: 'Details: Needs attention' })
    )
    await expect.element(detail).toBeVisible()

    await userEvent.unhover(
      screen.getByRole('button', { name: 'Details: Needs attention' })
    )
    await expect.element(detail).not.toBeInTheDocument()
  })

  it('opens on a click or tap and stays until Escape', async () => {
    const screen = await render(
      <StatusBadge label='Paused' detail='Paused until 10:00.' />
    )
    const button = screen.getByRole('button', { name: 'Details: Paused' })

    await userEvent.click(button)
    const detail = screen.getByText('Paused until 10:00.')
    await expect.element(detail).toBeVisible()
    // A click pins it: moving the pointer away keeps it open.
    await userEvent.unhover(button)
    await expect.element(detail).toBeVisible()

    await userEvent.keyboard('{Escape}')
    await expect.element(detail).not.toBeInTheDocument()
  })
})
