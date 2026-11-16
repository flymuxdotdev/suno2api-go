import { describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { userEvent } from 'vitest/browser'
import { Pagination } from './pagination'

function renderPagination(pageIndex: number, rowCount: number) {
  const onPageChange = vi.fn()
  const onPageSizeChange = vi.fn()
  const screen = render(
    <Pagination
      pageIndex={pageIndex}
      pageSize={20}
      rowCount={rowCount}
      onPageChange={onPageChange}
      onPageSizeChange={onPageSizeChange}
    />
  )
  return { screen, onPageChange, onPageSizeChange }
}

describe('Pagination', () => {
  it('shows the total and marks the current page', async () => {
    const { screen } = renderPagination(1, 45)
    const { getByRole, getByText } = await screen

    await expect.element(getByText('Total: 45')).toBeInTheDocument()
    await expect
      .element(getByRole('button', { name: 'Go to page 2' }))
      .toHaveAttribute('aria-current', 'page')
    await expect
      .element(getByRole('button', { name: 'Go to page 1' }))
      .not.toHaveAttribute('aria-current')
  })

  it('moves between pages and disables the ends', async () => {
    const { screen, onPageChange } = renderPagination(0, 45)
    const { getByRole } = await screen

    await expect
      .element(getByRole('button', { name: 'Go to previous page' }))
      .toBeDisabled()
    await userEvent.click(getByRole('button', { name: 'Go to next page' }))
    expect(onPageChange).toHaveBeenLastCalledWith(1)
    await userEvent.click(getByRole('button', { name: 'Go to last page' }))
    expect(onPageChange).toHaveBeenLastCalledWith(2)
    await userEvent.click(getByRole('button', { name: 'Go to page 3' }))
    expect(onPageChange).toHaveBeenLastCalledWith(2)
  })

  it('keeps one page for an empty list', async () => {
    const { screen } = renderPagination(0, 0)
    const { getByRole, getByText } = await screen

    await expect.element(getByText('Total: 0')).toBeInTheDocument()
    await expect
      .element(getByRole('button', { name: 'Go to page 1' }))
      .toHaveAttribute('aria-current', 'page')
    await expect
      .element(getByRole('button', { name: 'Go to next page' }))
      .toBeDisabled()
  })
})
