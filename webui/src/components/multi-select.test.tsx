import { useState } from 'react'
import { describe, expect, it } from 'vitest'
import { render } from 'vitest-browser-react'
import { userEvent } from 'vitest/browser'
import { MultiSelect, type MultiSelectOption } from './multi-select'

const OPTIONS: MultiSelectOption[] = [
  { value: 'r1', label: 'Editors', hint: 'editor' },
  { value: 'r2', label: 'Support', hint: 'support', badge: 'Super' },
  { value: 'r3', label: 'Billing', hint: 'billing' },
]

const TEXTS = {
  placeholder: 'Select roles',
  emptyText: 'No roles defined.',
  searchPlaceholder: 'Search roles...',
  noMatchText: 'No roles match.',
}

function Picker({ initial = [] as string[] }) {
  const [value, setValue] = useState(initial)
  return (
    <>
      <MultiSelect
        aria-label='Roles'
        options={OPTIONS}
        value={value}
        onChange={setValue}
        {...TEXTS}
      />
      <output>{value.join(',')}</output>
    </>
  )
}

describe('MultiSelect', () => {
  it('adds and removes options and stays open for more', async () => {
    const screen = await render(<Picker initial={['r2']} />)
    const field = screen.getByRole('combobox', { name: 'Roles' })
    await expect.element(field).toHaveTextContent('Support')

    await userEvent.click(field)
    await expect
      .element(screen.getByRole('option', { name: /Support/ }))
      .toHaveAttribute('aria-checked', 'true')
    await userEvent.click(screen.getByRole('option', { name: /Editors/ }))
    await userEvent.click(screen.getByRole('option', { name: /Support/ }))

    // Still open after two picks.
    await expect
      .element(screen.getByRole('option', { name: /Editors/ }))
      .toHaveAttribute('aria-checked', 'true')
    await expect
      .element(screen.getByRole('option', { name: /Support/ }))
      .toHaveAttribute('aria-checked', 'false')

    await userEvent.keyboard('{Escape}')
    expect(screen.container.querySelector('output')?.textContent).toBe('r1')
    await expect.element(field).toHaveTextContent('Editors')
    await expect.element(field).not.toHaveTextContent('Support')
  })

  it('searches by label or hint', async () => {
    const screen = await render(<Picker />)
    await expect
      .element(screen.getByRole('combobox', { name: 'Roles' }))
      .toHaveTextContent('Select roles')

    await userEvent.click(screen.getByRole('combobox', { name: 'Roles' }))
    await userEvent.type(screen.getByPlaceholder('Search roles...'), 'bill')
    await expect
      .element(screen.getByRole('option', { name: /Billing/ }))
      .toBeVisible()
    await expect
      .element(screen.getByRole('option', { name: /Editors/ }))
      .not.toBeInTheDocument()

    await userEvent.fill(screen.getByPlaceholder('Search roles...'), 'zzz')
    await expect.element(screen.getByText('No roles match.')).toBeVisible()
  })

  it('is disabled with a note when there is nothing to choose', async () => {
    const screen = await render(
      <MultiSelect
        aria-label='Roles'
        options={[]}
        value={[]}
        onChange={() => {}}
        {...TEXTS}
      />
    )
    const field = screen.getByRole('combobox', { name: 'Roles' })
    await expect.element(field).toBeDisabled()
    await expect.element(field).toHaveTextContent('No roles defined.')
  })
})
