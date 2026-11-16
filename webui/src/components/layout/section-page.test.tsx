import { describe, expect, it } from 'vitest'
import { render } from 'vitest-browser-react'
import { PageActions, PageFooter, SectionPage } from './section-page'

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
})
