import { useState } from 'react'
import {
  Coins,
  FlaskConical,
  KeyRound,
  MoreHorizontal,
  Power,
  PowerOff,
  TimerReset,
  Trash2,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { ConfirmDialog } from '@/components/confirm-dialog'
import { useAccountAction } from '../api'
import type { SunoAccount } from '../data/types'
import {
  ACTION_LABELS,
  SUGGESTED_ACTION,
  accountState,
  type AccountAction,
} from '../lib/state'

const ICONS: Record<AccountAction, typeof Power> = {
  enable: Power,
  disable: PowerOff,
  delete: Trash2,
  clearCooldown: TimerReset,
  refreshBilling: Coins,
  refreshToken: KeyRound,
  test: FlaskConical,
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
  const run = useAccountAction()
  const action = SUGGESTED_ACTION[accountState(account, now)]
  if (!action) return null
  const Icon = ICONS[action]
  return (
    <Button
      size='sm'
      variant='outline'
      className='h-7 gap-1 border-amber-500/40 bg-amber-500/10 px-2 text-amber-700 hover:bg-amber-500/20 dark:text-amber-300'
      disabled={run.isPending}
      onClick={() => run.mutate({ action, ids: [account.id] })}
    >
      <Icon className='size-3.5' />
      {!compact && t(ACTION_LABELS[action])}
    </Button>
  )
}

/** The ⋯ menu: every action for one account. */
export function AccountMenu({
  account,
  now,
}: {
  account: SunoAccount
  now: number
}) {
  const { t } = useTranslation()
  const run = useAccountAction()
  const [confirmDelete, setConfirmDelete] = useState(false)
  const state = accountState(account, now)
  const go = (action: AccountAction) =>
    run.mutate({ action, ids: [account.id] })

  const item = (action: AccountAction) => {
    const Icon = ICONS[action]
    return (
      <DropdownMenuItem key={action} onSelect={() => go(action)}>
        <Icon />
        {t(ACTION_LABELS[action])}
      </DropdownMenuItem>
    )
  }

  return (
    <>
      <DropdownMenu modal={false}>
        <DropdownMenuTrigger asChild>
          <Button
            variant='ghost'
            size='icon'
            className='size-7'
            aria-label={t('More actions')}
          >
            <MoreHorizontal className='size-4' />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align='end' className='w-44'>
          {item('test')}
          {item('refreshBilling')}
          {item('refreshToken')}
          {state === 'cooldown' && item('clearCooldown')}
          {account.status === 'disabled' ? item('enable') : item('disable')}
          <DropdownMenuSeparator />
          <DropdownMenuItem
            variant='destructive'
            onSelect={() => setConfirmDelete(true)}
          >
            <Trash2 />
            {t('Delete')}
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
      <ConfirmDialog
        open={confirmDelete}
        onOpenChange={setConfirmDelete}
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
            { onSuccess: () => setConfirmDelete(false) }
          )
        }
      />
    </>
  )
}
