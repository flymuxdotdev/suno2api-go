import { useState } from 'react'
import { describe, expect, it } from 'vitest'
import { render } from 'vitest-browser-react'
import type { AccountModel } from '../data/types'
import type { ModelMappingEntry } from '../lib/models'
import { AccountModelsPicker } from './account-models-picker'

function Harness({ fetchedModels }: { fetchedModels?: AccountModel[] }) {
  const [models, setModels] = useState<AccountModel[]>([
    {
      name: 'v6',
      mv: 'chirp-hawk',
      label: 'v6',
      description: '',
      isDefault: true,
    },
  ])
  const [entries, setEntries] = useState<ModelMappingEntry[]>([])
  const [extra, setExtra] = useState<AccountModel[]>([])

  return (
    <AccountModelsPicker
      models={models}
      onModelsChange={setModels}
      mappingEntries={entries}
      onMappingEntriesChange={setEntries}
      extraOptions={extra}
      onFetchLatest={
        fetchedModels
          ? () => {
              setExtra(fetchedModels)
              setModels(fetchedModels)
            }
          : undefined
      }
      idPrefix='test'
    />
  )
}

describe('AccountModelsPicker', () => {
  it('picks and removes models via searchable select dropdown and overrides selection on fetch latest', async () => {
    const latest: AccountModel[] = [
      {
        name: 'v6-mini',
        mv: 'chirp-goose',
        label: 'v6-mini',
        description: '',
        isDefault: true,
      },
    ]
    const screen = await render(<Harness fetchedModels={latest} />)

    // Initial selected chip is shown in the select box.
    await expect
      .element(screen.getByTestId('test-selected-model-chirp-hawk'))
      .toBeVisible()

    // Open dropdown and toggle v6-wild on.
    await screen.getByTestId('test-models-select').click()
    await screen.getByTestId('test-option-chirp-hawk-wild').click()
    await expect
      .element(screen.getByTestId('test-selected-model-chirp-hawk-wild'))
      .toBeVisible()

    // Close dropdown by pressing Escape, then click Fetch latest models.
    await screen.getByPlaceholder('Search models…').fill('v6')
    await screen.getByTestId('test-models-select').click({ force: true })
    await screen.getByTestId('test-fetch-latest-models').click()

    // Selection is reset and overridden with the latest fetched models only.
    await expect
      .element(screen.getByTestId('test-selected-model-chirp-goose'))
      .toBeVisible()
    await expect
      .element(screen.getByTestId('test-selected-model-chirp-hawk'))
      .not.toBeInTheDocument()
  })

  it('supports adding custom model mappings (e.g. ABC -> ABC) in the mapping tab', async () => {
    const screen = await render(<Harness />)

    await screen.getByTestId('test-mode-mapping').click()
    await screen.getByTestId('test-add-mapping').click()

    const fromInput = screen.getByPlaceholder('Request model (e.g. v6 or ABC)')
    const toInput = screen.getByPlaceholder(
      'Actual model (e.g. chirp-goose or ABC)'
    )

    await fromInput.fill('ABC')
    await toInput.fill('ABC')

    await expect.element(fromInput).toHaveValue('ABC')
    await expect.element(toInput).toHaveValue('ABC')

    // '*' is refused: model names match exactly.
    await toInput.fill('ABC*')
    await expect
      .element(
        screen.getByText(
          'Model names must match exactly; "*" is not supported.'
        )
      )
      .toBeVisible()
  })
})
