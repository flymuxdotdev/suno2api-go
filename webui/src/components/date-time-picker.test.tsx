import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { userEvent } from 'vitest/browser'
import { DateTimePicker } from './date-time-picker'

function Field({
  initial = '',
  onChange,
}: {
  initial?: string
  onChange: (value: string) => void
}) {
  const [value, setValue] = useState(initial)
  return (
    <DateTimePicker
      aria-label='Expires'
      value={value}
      onChange={(next) => {
        setValue(next)
        onChange(next)
      }}
      placeholder='Never expires'
    />
  )
}

describe('DateTimePicker', () => {
  it('picks a day from the calendar', async () => {
    const onChange = vi.fn()
    const screen = await render(<Field onChange={onChange} />)
    const field = screen.getByRole('button', { name: 'Expires' })
    await expect.element(field).toHaveTextContent('Never expires')

    await userEvent.click(field)
    // The 15th is always inside the month shown.
    await userEvent.click(screen.getByRole('button', { name: /15th/ }))

    expect(onChange).toHaveBeenLastCalledWith(
      expect.stringMatching(/^\d{4}-\d{2}-15T\d{2}:\d{2}$/)
    )
  })

  it('shows the value, changes its time and clears it', async () => {
    const onChange = vi.fn()
    const screen = await render(
      <Field initial='2026-11-20T08:30' onChange={onChange} />
    )
    const field = screen.getByRole('button', { name: 'Expires' })
    await expect.element(field).toHaveTextContent('Nov 20, 2026 8:30 AM')

    await userEvent.click(field)
    const time = screen.getByLabelText('Time')
    await expect.element(time).toHaveValue('08:30')
    await userEvent.fill(time, '21:45')
    expect(onChange).toHaveBeenLastCalledWith('2026-11-20T21:45')
    // The open popover hides the rest of the page; close it to read the field.
    await userEvent.keyboard('{Escape}')
    await expect.element(field).toHaveTextContent('Nov 20, 2026 9:45 PM')

    await userEvent.click(field)
    await userEvent.click(screen.getByRole('button', { name: 'Clear' }))
    expect(onChange).toHaveBeenLastCalledWith('')
    await expect.element(field).toHaveTextContent('Never expires')
  })
})
