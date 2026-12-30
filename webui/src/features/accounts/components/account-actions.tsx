import { useState } from 'react'
import {
  Activity,
  Boxes,
  Coins,
  KeyRound,
  MoreHorizontal,
  Power,
  PowerOff,
  RefreshCw,
  RotateCcw,
  TimerReset,
  Trash2,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useCan } from '@/lib/session'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { ConfirmDialog } from '@/components/confirm-dialog'
import { useAccountAction, useCheckAccountConnectivity } from '../api'
import type { SunoAccount } from '../data/types'
import {
  ACTION_LABELS,
  SUGGESTED_ACTION,
  accountState,
  type AccountAction,
} from '../lib/state'
import { AccountModelsDialog } from './account-models-dialog'
import { ReimportTokenDialog } from './reimport-token-dialog'

const ICONS: Record<AccountAction, typeof Power> = {
  enable: Power,
  disable: PowerOff,
  delete: Trash2,
  clearCooldown: TimerReset,
  refreshBilling: Coins,
  refreshToken: KeyRound,
  resetSuccess: RotateCcw,
  resetFailures: RotateCcw,
}

/** The one amber button a card offers for its state, if any. */
export function SuggestedAction({
  account,
  now,
  compact,
}: {
  account: SunoAccount
  now: number
  compact?: boolean
}) {
  const { t } = useTranslation()
  const can = useCan()
  const run = useAccountAction()
  const action = SUGGESTED_ACTION[accountState(account, now)]
  if (!action || !can('account:update')) return null
  const isV0Check = account.authType === 'v0' && action === 'refreshToken'
  const Icon = isV0Check ? Activity : ICONS[action]
  const label = isV0Check ? t('Test connectivity') : t(ACTION_LABELS[action])
  return (
    <Button
      size='sm'
      variant='outline'
      className='h-7 gap-1 border-amber-500/40 bg-amber-500/10 px-2 text-amber-700 hover:bg-amber-500/20 dark:text-amber-300'
      disabled={run.isPending}
      onClick={() => run.mutate({ action, ids: [account.id] })}
    >
      <Icon className='size-3.5' />
      {!compact && label}
    </Button>
  )
}

/**
 * The ⋯ menu: reset failures and the models, then re-import
 * the token, then delete. Everything else has a button on the card.
 */
export function AccountMenu({ account }: { account: SunoAccount }) {
  const { t } = useTranslation()
  const can = useCan()
  const canUpdate = can('account:update')
  const canDelete = can('account:delete')
  const run = useAccountAction()
  const checkConn = useCheckAccountConnectivity()
  const isV0 = account.authType === 'v0'
  const [open, setOpen] = useState<'models' | 'reimport' | 'delete' | null>(
    null
  )
  const close = () => setOpen(null)
  const noFailures =
    account.failureCount === 0 && account.refreshFailureCount === 0

  return (
    <>
      <DropdownMenu modal={false}>
        <DropdownMenuTrigger asChild>
          <Button
            variant='ghost'
            size='icon'
            className='size-7'
            aria-label={t('Actions for {{name}}', { name: account.name })}
          >
            <MoreHorizontal className='size-4' />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align='end' className='w-44'>
          {canUpdate && (
            <DropdownMenuItem
              disabled={noFailures || run.isPending}
              onSelect={() =>
                run.mutate({ action: 'resetFailures', ids: [account.id] })
              }
            >
              <RotateCcw />
              {t('Reset failure count')}
            </DropdownMenuItem>
          )}
          <DropdownMenuItem onSelect={() => setOpen('models')}>
            <Boxes />
            {t('Available models')}
          </DropdownMenuItem>
          {canUpdate && (
            <>
              <DropdownMenuSeparator />
              {isV0 ? (
                <DropdownMenuItem
                  disabled={
                    account.status === 'disabled' || checkConn.isPending
                  }
                  onSelect={() => checkConn.mutate(account.id)}
                >
                  <Activity />
                  {t('Test connectivity')}
                </DropdownMenuItem>
              ) : (
                <DropdownMenuItem
                  disabled={account.status === 'disabled' || run.isPending}
                  onSelect={() =>
                    run.mutate({ action: 'refreshToken', ids: [account.id] })
                  }
                >
                  <KeyRound />
                  {t('Refresh token')}
                </DropdownMenuItem>
              )}
              <DropdownMenuItem onSelect={() => setOpen('reimport')}>
                <RefreshCw />
                {isV0 ? t('Replace API key') : t('Re-import token')}
              </DropdownMenuItem>
            </>
          )}
          {canDelete && (
            <>
              <DropdownMenuSeparator />
              <DropdownMenuItem
                variant='destructive'
                onSelect={() => setOpen('delete')}
              >
                <Trash2 />
                {t('Delete account')}
              </DropdownMenuItem>
            </>
          )}
        </DropdownMenuContent>
      </DropdownMenu>
      <AccountModelsDialog
        account={account}
        open={open === 'models'}
        onClose={close}
      />
      {canUpdate && (
        <ReimportTokenDialog
          account={account}
          open={open === 'reimport'}
          onClose={close}
        />
      )}
      {canDelete && (
        <ConfirmDialog
          open={open === 'delete'}
          onOpenChange={(o) => !o && close()}
          destructive
          title={t('Delete account')}
          desc={t(
            '{{name}} will be removed from the pool. Its usage history is kept.',
            { name: account.name }
          )}
          confirmText={t('Delete')}
          isLoading={run.isPending}
          handleConfirm={() =>
            run.mutate(
              { action: 'delete', ids: [account.id] },
              { onSuccess: close }
            )
          }
        />
      )}
    </>
  )
}
