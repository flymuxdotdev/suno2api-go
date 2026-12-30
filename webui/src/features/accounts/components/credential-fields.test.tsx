import { useState } from 'react'
import { describe, expect, it } from 'vitest'
import { render } from 'vitest-browser-react'
import { EMPTY_DRAFT, type CredentialDraft } from '../lib/credentials'
import { CredentialFields } from './credential-fields'

function Harness({ onChange }: { onChange: (v: CredentialDraft) => void }) {
  const [draft, setDraft] = useState<CredentialDraft>(EMPTY_DRAFT)
  return (
    <CredentialFields
      type='oauth'
      value={draft}
      onChange={(next) => {
        setDraft(next)
        onChange(next)
      }}
      idPrefix='test'
    />
  )
}

describe('CredentialFields', () => {
  it('preserves sessionId when pasting exporter JSON', async () => {
    let latest: CredentialDraft = EMPTY_DRAFT
    const screen = await render(<Harness onChange={(v) => (latest = v)} />)

    const input = screen.getByLabelText(/Refresh Token/)
    await input.fill('{"refreshToken":"tok_123","sessionId":"sess_abc"}')

    expect(latest).toEqual({
      ...EMPTY_DRAFT,
      refreshToken: 'tok_123',
      sessionId: 'sess_abc',
    })
  })
})
