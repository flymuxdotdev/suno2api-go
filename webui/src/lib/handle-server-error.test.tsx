import { apiError } from '@/test-utils/api'
import { toast } from 'sonner'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { Toaster } from '@/components/ui/sonner'
import { handleServerError } from './handle-server-error'

async function renderToaster() {
  return render(<Toaster />)
}

afterEach(() => {
  vi.unstubAllEnvs()
})

describe('handleServerError', () => {
  it('renders semantic top-right richColors toasts with floating shadow', async () => {
    const screen = await renderToaster()

    toast.success('Saved settings')
    const successEl = screen.getByText('Saved settings')
    await expect.element(successEl).toBeVisible()
    const successToast = successEl
      .element()
      .closest<HTMLElement>('[data-sonner-toast]')!
    expect(successToast).toHaveAttribute('data-type', 'success')
    expect(successToast).toHaveAttribute('data-rich-colors', 'true')
    expect(successToast).toHaveAttribute('data-y-position', 'top')
    expect(successToast).toHaveAttribute('data-x-position', 'right')
    expect(successToast.style.boxShadow).toBe('var(--toast-shadow)')

    toast.error('Save failed')
    const errorEl = screen.getByText('Save failed')
    await expect.element(errorEl).toBeVisible()
    const errorToast = errorEl.element().closest('[data-sonner-toast]')
    expect(errorToast).toHaveAttribute('data-type', 'error')
    expect(errorToast).toHaveAttribute('data-rich-colors', 'true')
  })

  it('toasts the translated message for a backend error code', async () => {
    const screen = await renderToaster()

    handleServerError(
      apiError(409, { code: 'role_in_use', message: 'Role in use' })
    )

    await expect
      .element(screen.getByText('This role is still assigned to users.'))
      .toBeVisible()
  })

  it('shows a generic message when the error is not recognised', async () => {
    const screen = await renderToaster()

    handleServerError(new Error('network'))

    await expect
      .element(screen.getByText('Something went wrong!'))
      .toBeVisible()
  })

  it('logs the error to the console in development', () => {
    const log = vi.spyOn(console, 'log').mockImplementation(() => {})
    const err = new Error('logged')

    handleServerError(err)

    expect(log).toHaveBeenCalledWith(err)

    log.mockRestore()
  })

  it('does not log the error to the console in production', () => {
    vi.stubEnv('DEV', false)

    const log = vi.spyOn(console, 'log').mockImplementation(() => {})

    handleServerError(new Error('not logged'))

    expect(log).not.toHaveBeenCalled()

    log.mockRestore()
  })
})
