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

  it('includes v6.1/v6.1-wild in presets and supports adding custom whitelist models', async () => {
    const screen = await render(<Harness />)

    // Fill preset models adds v6.1 and v6.1-wild.
    await screen.getByRole('button', { name: 'Fill preset models' }).click()
    await expect
      .element(screen.getByTestId('test-selected-model-chirp-junco'))
      .toBeVisible()
    await expect
      .element(screen.getByTestId('test-selected-model-chirp-junco-wild'))
      .toBeVisible()

    // Add custom model with explicit MV.
    await screen.getByTestId('test-custom-model-name').fill('v6.2')
    await screen.getByTestId('test-custom-model-mv').fill('chirp-v62')
    await screen.getByTestId('test-add-custom-model').click()
    await expect
      .element(screen.getByTestId('test-selected-model-chirp-v62'))
      .toBeVisible()

    // Add custom model without MV (defaults MV to Name).
    await screen.getByTestId('test-custom-model-name').fill('v7')
    await screen.getByTestId('test-add-custom-model').click()
    await expect
      .element(screen.getByTestId('test-selected-model-v7'))
      .toBeVisible()
  })

  it('shows mapping-only empty state in whitelist when model mapping is configured', async () => {
    const screen = await render(<Harness />)

    // Clear whitelist -> both empty -> shows preset-models hint.
    await screen.getByRole('button', { name: 'Clear all models' }).click()
    await expect
      .element(
        screen.getByText(
          'Select allowed models. Leave empty to support preset models only.'
        )
      )
      .toBeVisible()

    // Add a mapping in the mapping tab, then switch back to whitelist.
    await screen.getByTestId('test-mode-mapping').click()
    await screen.getByTestId('test-add-mapping').click()
    await screen
      .getByPlaceholder('Request model (e.g. v6 or ABC)')
      .fill('v6-mini')
    await screen
      .getByPlaceholder('Actual model (e.g. chirp-goose or ABC)')
      .fill('v5-mini')
    await screen.getByTestId('test-mode-whitelist').click()

    await expect
      .element(
        screen.getByText(
          'Whitelist is empty. Only models configured in Model mapping are allowed.'
        )
      )
      .toBeVisible()
    await expect
      .element(
        screen.getByText(
          'Select allowed models. Leave empty to support preset models only.'
        )
      )
      .not.toBeInTheDocument()
  })
})
