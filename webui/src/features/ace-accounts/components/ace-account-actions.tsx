import { useState } from 'react'
import {
  Coins,
  KeyRound,
  MoreHorizontal,
  Play,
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
import { Switch } from '@/components/ui/switch'
import { ConfirmDialog } from '@/components/confirm-dialog'
import { useAceAccountAction } from '../api'
import {
  ACE_ACTION_LABELS,
  ACE_SUGGESTED_ACTION,
  type AceAccount,
  type AceAccountAction,
  aceAccountState,
} from '../types'

const ICONS: Record<AceAccountAction, typeof Power> = {
  enable: Power,
  disable: PowerOff,
  delete: Trash2,
  clearCooldown: TimerReset,
  refreshBilling: Coins,
  refreshToken: KeyRound,
  resetSuccess: RotateCcw,
  resetFailures: RotateCcw,
}

export function AceAccountSwitch({ account }: { account: AceAccount }) {
  const { t } = useTranslation()
  const can = useCan()
  const run = useAceAccountAction()
  const enabled = account.status !== 'disabled'
  return (
    <Switch
      checked={enabled}
      disabled={!can('account:update') || run.isPending}
      onCheckedChange={(on) =>
        run.mutate({ action: on ? 'enable' : 'disable', ids: [account.id] })
      }
      aria-label={
        enabled
          ? t('Disable {{name}}', { name: account.name })
          : t('Enable {{name}}', { name: account.name })
      }
    />
  )
}

export function AceSuggestedAction({
  account,
  now,
  compact,
}: {
  account: AceAccount
  now: number
  compact?: boolean
}) {
  const { t } = useTranslation()
  const can = useCan()
  const run = useAceAccountAction()
  const action = ACE_SUGGESTED_ACTION[aceAccountState(account, now)]
  if (!action || !can('account:update')) return null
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
      {!compact && t(ACE_ACTION_LABELS[action])}
    </Button>
  )
}

export function AceAccountMenu({
  account,
  onReimport,
  onTest,
}: {
  account: AceAccount
  onReimport: () => void
  onTest: () => void
}) {
  const { t } = useTranslation()
  const can = useCan()
  const canUpdate = can('account:update')
  const canDelete = can('account:delete')
  const run = useAceAccountAction()
  const [confirmDelete, setConfirmDelete] = useState(false)
  const noFailures =
    account.failureCount === 0 && account.refreshFailureCount === 0

  if (!canUpdate && !canDelete) return null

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
            <>
              <DropdownMenuItem onSelect={onTest}>
                <Play />
                {t('Test ACE generation')}
              </DropdownMenuItem>
              <DropdownMenuItem
                disabled={noFailures || run.isPending}
                onSelect={() =>
                  run.mutate({ action: 'resetFailures', ids: [account.id] })
                }
              >
                <RotateCcw />
                {t('Reset failure count')}
              </DropdownMenuItem>
              <DropdownMenuSeparator />
              <DropdownMenuItem
                disabled={account.status === 'disabled' || run.isPending}
                onSelect={() =>
                  run.mutate({ action: 'refreshToken', ids: [account.id] })
                }
              >
                <KeyRound />
                {t('Refresh token')}
              </DropdownMenuItem>
              <DropdownMenuItem onSelect={onReimport}>
                <RefreshCw />
                {t('Re-import ACE session')}
              </DropdownMenuItem>
            </>
          )}
          {canDelete && (
            <>
              <DropdownMenuSeparator />
              <DropdownMenuItem
                variant='destructive'
                onSelect={() => setConfirmDelete(true)}
              >
                <Trash2 />
                {t('Delete account')}
              </DropdownMenuItem>
            </>
          )}
        </DropdownMenuContent>
      </DropdownMenu>

      {canDelete && (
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
      )}
    </>
  )
}
