import '@/styles/index.css'
import { describe, expect, it } from 'vitest'
import { render } from 'vitest-browser-react'
import {
  PageActions,
  PageFloating,
  PageFooter,
  SectionPage,
} from './section-page'

describe('SectionPage', () => {
  it('shows the title and actions, and moves PageFooter into the footer bar', async () => {
    const screen = await render(
      <SectionPage title='Users' actions={<button type='button'>Add</button>}>
        <p>Body</p>
        <PageFooter>
          <span>Page 1 of 3</span>
        </PageFooter>
      </SectionPage>
    )

    await expect
      .element(screen.getByRole('heading', { level: 1, name: 'Users' }))
      .toBeVisible()
    await expect
      .element(screen.getByRole('button', { name: 'Add' }))
      .toBeVisible()

    const body = screen.getByText('Body').element().parentElement
    const footer = screen.getByText('Page 1 of 3').element().parentElement
    await expect.element(screen.getByText('Page 1 of 3')).toBeVisible()
    expect(footer).not.toBe(body)
    expect(footer?.className).toContain('border-t')
    // The footer bar comes after the body, at the bottom of the page.
    expect(
      body!.compareDocumentPosition(footer!) & Node.DOCUMENT_POSITION_FOLLOWING
    ).toBeTruthy()
  })

  it('moves PageActions into the title row, after the page actions', async () => {
    const screen = await render(
      <SectionPage
        title='Breakers'
        actions={<button type='button'>Help</button>}
      >
        <form>
          <PageActions>
            <button type='button'>Save</button>
          </PageActions>
        </form>
      </SectionPage>
    )

    const save = screen.getByRole('button', { name: 'Save' }).element()
    const help = screen.getByRole('button', { name: 'Help' }).element()
    expect(save.parentElement).toBe(help.parentElement)
    expect(save.closest('form')).toBeNull()
    expect(
      help.compareDocumentPosition(save) & Node.DOCUMENT_POSITION_FOLLOWING
    ).toBeTruthy()
  })

  it('renders PageFooter in place outside a SectionPage', async () => {
    const screen = await render(
      <div data-testid='host'>
        <PageFooter>
          <span>Inline</span>
        </PageFooter>
      </div>
    )
    expect(screen.getByText('Inline').element().parentElement).toBe(
      screen.getByTestId('host').element()
    )
  })

  it('pins PageFloating to the bottom of the body above PageFooter in fixed pages without shrinking content', async () => {
    const view = (showBar: boolean) => (
      <div className='flex h-[600px] flex-col'>
        <SectionPage fixed title='Keys'>
          <div className='flex min-h-0 flex-1 flex-col gap-3'>
            <div data-testid='list' className='min-h-40 flex-1 overflow-auto'>
              <p>Row 1</p>
            </div>
            {showBar && (
              <PageFloating>
                <div data-testid='bar' className='h-10'>
                  2 selected
                </div>
              </PageFloating>
            )}
          </div>
          <PageFooter>
            <div data-testid='footer' className='h-8'>
              Page 1 of 1
            </div>
          </PageFooter>
        </SectionPage>
      </div>
    )

    const screen = await render(view(false))
    const listHeightBefore = screen
      .getByTestId('list')
      .element()
      .getBoundingClientRect().height

    await screen.rerender(view(true))

    const bar = screen.getByTestId('bar').element()
    const list = screen.getByTestId('list').element()
    const footer = screen.getByTestId('footer').element().parentElement!

    // Floating bar is portaled out of the list wrapper into the SectionPage slot
    // and does not shrink the list container when it appears.
    expect(list.parentElement!.contains(bar)).toBe(false)
    expect(list.getBoundingClientRect().height).toBe(listHeightBefore)

    // Floating bar sits pinned 24px (bottom-6) above the footer bar, regardless of how few rows exist.
    const barRect = bar.getBoundingClientRect()
    const footerRect = footer.getBoundingClientRect()
    expect(Math.round(footerRect.top - barRect.bottom)).toBe(24)
  })

  it('pins PageFloating to the bottom of a short non-fixed page too', async () => {
    const screen = await render(
      <div className='flex min-h-[600px] flex-col'>
        <SectionPage title='Groups'>
          <div className='space-y-3'>
            <p>Only one row</p>
            <PageFloating>
              <div data-testid='bar' className='h-10'>
                1 selected
              </div>
            </PageFloating>
          </div>
        </SectionPage>
      </div>
    )

    const bar = screen.getByTestId('bar').element()
    const main = bar.closest('main')!
    const barRect = bar.getBoundingClientRect()
    const mainRect = main.getBoundingClientRect()
    expect(Math.round(mainRect.bottom - barRect.bottom)).toBe(24)
  })
})
