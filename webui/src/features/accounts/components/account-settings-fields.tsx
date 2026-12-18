import { useTranslation } from 'react-i18next'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Combobox } from '@/components/combobox'
import { useGroupOptions } from '@/features/groups/api'
import { useProxies } from '../api'
import {
  type AccountSettings,
  DIRECT,
  MAX_INT32,
  NO_GROUP,
} from '../lib/settings'
import { Field } from './credential-fields'

type AccountSettingsFieldsProps = {
  value: AccountSettings
  onChange: (value: AccountSettings) => void
  /** Prefix for the inputs' ids, unique per form. */
  idPrefix: string
}

/** Group, weight (load factor) and proxy, shared by every add flow. */
export function AccountSettingsFields({
  value,
  onChange,
  idPrefix,
}: AccountSettingsFieldsProps) {
  const { t } = useTranslation()
  const groups = useGroupOptions()
  const proxies = useProxies()
  const set = (patch: Partial<AccountSettings>) =>
    onChange({ ...value, ...patch })

  return (
    <>
      <Field
        label={t('Account group')}
        hint={t(
          'Optional. API keys bound to a group are only scheduled onto accounts in that group.'
        )}
      >
        <Select
          value={value.groupId}
          onValueChange={(groupId) => set({ groupId })}
        >
          <SelectTrigger className='w-full' aria-label={t('Account group')}>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value={NO_GROUP}>{t('Ungrouped')}</SelectItem>
            {groups.map((g) => (
              <SelectItem key={g.id} value={g.id}>
                {g.name}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </Field>

      <Field
        id={`${idPrefix}-weight`}
        label={t('Weight (load factor)')}
        hint={t(
          'Share of work among accounts of the same priority: 2 takes twice what 1 does.'
        )}
      >
        <Input
          id={`${idPrefix}-weight`}
          type='number'
          min={1}
          max={MAX_INT32}
          value={value.weight}
          onChange={(e) => set({ weight: e.target.value })}
        />
      </Field>

      <Field
        id={`${idPrefix}-max-concurrency`}
        label={t('Max concurrency')}
        hint={t(
          'Maximum concurrent generation tasks for this account. Set to 0 for unlimited (default 5).'
        )}
      >
        <Input
          id={`${idPrefix}-max-concurrency`}
          type='number'
          min={0}
          max={MAX_INT32}
          value={value.maxConcurrency}
          onChange={(e) => set({ maxConcurrency: e.target.value })}
        />
      </Field>

      <Field
        label={t('Proxy')}
        hint={t(
          'Picked from the managed proxies (Proxies page). Direct uses the server’s own IP.'
        )}
      >
        <Combobox
          className='w-full font-mono text-xs'
          aria-label={t('Proxy')}
          placeholder={t('Choose a proxy')}
          searchPlaceholder={t('Search address or name')}
          noMatchText={t('No proxy matches.')}
          value={value.proxyId}
          onChange={(proxyId) => set({ proxyId: proxyId || DIRECT })}
          options={[
            { value: DIRECT, label: t('Direct') },
            ...proxies.map((p) => ({
              value: p.id,
              label: p.display,
              keywords: [p.name],
            })),
          ]}
        />
      </Field>
    </>
  )
}
