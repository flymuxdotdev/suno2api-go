import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { userEvent } from 'vitest/browser'
import { Combobox, type ComboboxOption } from './combobox'

const COUNTRIES: ComboboxOption[] = [
  { value: 'US', label: 'United States / 美国', hint: 'US' },
  { value: 'JP', label: 'Japan / 日本', hint: 'JP' },
]

function Field({
  initial = '',
  options = COUNTRIES,
  onChange,
  acceptTyped,
}: {
  initial?: string
  options?: ComboboxOption[]
  onChange: (value: string) => void
  acceptTyped?: (typed: string) => string | null
}) {
  const [value, setValue] = useState(initial)
  return (
    <Combobox
      aria-label='Country'
      options={options}
      value={value}
      onChange={(next) => {
        setValue(next)
        onChange(next)
      }}
      placeholder='Choose a country'
      searchPlaceholder='Search...'
      noMatchText='No match.'
      acceptTyped={acceptTyped}
    />
  )
}

describe('Combobox', () => {
  it('finds an option by any of its words and closes on the pick', async () => {
    const onChange = vi.fn()
    const screen = await render(<Field onChange={onChange} />)
    const field = screen.getByRole('combobox', { name: 'Country' })
    await expect.element(field).toHaveTextContent('Choose a country')

    await userEvent.click(field)
    await userEvent.fill(screen.getByPlaceholder('Search...'), '日本')
    await expect
      .element(screen.getByRole('option', { name: /United States/ }))
      .not.toBeInTheDocument()
    await userEvent.click(screen.getByRole('option', { name: /Japan/ }))

    expect(onChange).toHaveBeenCalledWith('JP')
    await expect.element(screen.getByRole('listbox')).not.toBeInTheDocument()
    await expect.element(field).toHaveTextContent('Japan / 日本JP')
  })

  it('takes typed text when it is allowed and not in the list', async () => {
    const onChange = vi.fn()
    const screen = await render(
      <Field
        options={[]}
        onChange={onChange}
        acceptTyped={(text) =>
          /^[A-Za-z]{2}$/.test(text) ? text.toUpperCase() : null
        }
      />
    )
    await userEvent.click(screen.getByRole('combobox', { name: 'Country' }))
    const search = screen.getByPlaceholder('Search...')

    await userEvent.fill(search, 'deu')
    await expect.element(screen.getByText('No match.')).toBeVisible()

    await userEvent.fill(search, 'de')
    await userEvent.click(screen.getByRole('option', { name: 'Use “DE”' }))
    expect(onChange).toHaveBeenCalledWith('DE')
    await expect
      .element(screen.getByRole('combobox', { name: 'Country' }))
      .toHaveTextContent('DE')
  })

  it('clears the choice', async () => {
    const onChange = vi.fn()
    const screen = await render(<Field initial='US' onChange={onChange} />)
    const field = screen.getByRole('combobox', { name: 'Country' })

    await userEvent.click(field)
    await userEvent.click(screen.getByRole('option', { name: 'Clear' }))

    expect(onChange).toHaveBeenCalledWith('')
    await expect.element(field).toHaveTextContent('Choose a country')
  })

  it('ignores empty or undefined keywords without crashing cmdk', async () => {
    const onChange = vi.fn()
    const options = [
      {
        value: 'p1',
        label: undefined as unknown as string,
        hint: undefined,
        keywords: ['', undefined as unknown as string, 'us-exit'],
      },
    ]
    const screen = await render(<Field options={options} onChange={onChange} />)

    await userEvent.click(screen.getByRole('combobox', { name: 'Country' }))
    await userEvent.fill(screen.getByPlaceholder('Search...'), 'us-exit')
    await userEvent.click(screen.getByRole('option'))
    expect(onChange).toHaveBeenCalledWith('p1')
  })
})
