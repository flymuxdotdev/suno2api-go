import { describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { SidebarProvider } from '@/components/ui/sidebar'
import { AppTitle } from './app-title'

vi.mock('@tanstack/react-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@tanstack/react-router')>()
  return {
    ...actual,
    Link: ({
      children,
      to,
      ...rest
    }: React.AnchorHTMLAttributes<HTMLAnchorElement> & {
      children?: React.ReactNode
      to: string
    }) => (
      <a href={to} {...rest}>
        {children}
      </a>
    ),
  }
})

describe('AppTitle', () => {
  it('links home with the wordmark and the collapsed mark', async () => {
    const screen = await render(
      <SidebarProvider defaultOpen>
        <AppTitle />
      </SidebarProvider>
    )
    const link = screen.getByRole('link', { name: 'SubStudio' })
    await expect.element(link).toHaveAttribute('href', '/')

    const images = Array.from(link.element().querySelectorAll('img'))
    expect(images.map((img) => img.getAttribute('src'))).toEqual([
      expect.stringContaining('substudio-logo'),
      expect.stringContaining('substudio-mark'),
    ])
    // Every image decodes, so neither asset path is broken.
    await vi.waitFor(() =>
      expect(images.every((img) => img.complete && img.naturalWidth > 0)).toBe(
        true
      )
    )
  })

  it('shows the app version from the build', async () => {
    const screen = await render(
      <SidebarProvider defaultOpen>
        <AppTitle />
      </SidebarProvider>
    )
    expect(__APP_VERSION__).toMatch(/^\d+\.\d+\.\d+/)
    await expect
      .element(screen.getByText(`v${__APP_VERSION__}`, { exact: true }))
      .toBeInTheDocument()
  })
})
