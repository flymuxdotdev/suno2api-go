import { useTranslation } from 'react-i18next'
import { useCan } from '@/lib/session'
import { Switch } from '@/components/ui/switch'
import { useAccountAction } from '../api'
import type { SunoAccount } from '../data/types'

/** Enables or disables one account. */
export function AccountSwitch({ account }: { account: SunoAccount }) {
  const { t } = useTranslation()
  const can = useCan()
  const run = useAccountAction()
  if (!can('account:update')) return null
  return (
    <Switch
      checked={account.status !== 'disabled'}
      disabled={run.isPending}
      onCheckedChange={(on) =>
        run.mutate({ action: on ? 'enable' : 'disable', ids: [account.id] })
      }
      aria-label={t('Enabled')}
    />
  )
}
