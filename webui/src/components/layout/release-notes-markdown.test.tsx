import { describe, expect, it } from 'vitest'
import { render } from 'vitest-browser-react'
import { ReleaseNotesMarkdown } from './release-notes-markdown'

describe('ReleaseNotesMarkdown', () => {
  it('renders headings, bullet items, inline code, links, and fenced code blocks', async () => {
    const md = [
      "## What's Changed",
      '',
      '- fix(suno): handle `RequestTimeout` cleanly (3ed99d2)',
      '- docs(install): see [install guide](https://example.com/install)',
      '',
      '## Docker Images',
      '',
      '```bash',
      'docker pull ghcr.io/flymuxdotdev/suno2api-go:v0.1.0-rc.22',
      '```',
      '',
      '**Full Changelog**: https://github.com/flymuxdotdev/suno2api-go/compare/v0.1.0-rc.21...v0.1.0-rc.22',
    ].join('\n')

    const screen = await render(<ReleaseNotesMarkdown content={md} />)

    await expect
      .element(screen.getByRole('heading', { name: "What's Changed" }))
      .toBeVisible()
    await expect.element(screen.getByText('RequestTimeout')).toBeVisible()
    await expect
      .element(screen.getByRole('link', { name: 'install guide' }))
      .toHaveAttribute('href', 'https://example.com/install')
    await expect
      .element(
        screen.getByText(
          'docker pull ghcr.io/flymuxdotdev/suno2api-go:v0.1.0-rc.22'
        )
      )
      .toBeVisible()
    await expect
      .element(
        screen.getByRole('link', {
          name: 'https://github.com/flymuxdotdev/suno2api-go/compare/v0.1.0-rc.21...v0.1.0-rc.22',
        })
      )
      .toBeVisible()
  })
})
