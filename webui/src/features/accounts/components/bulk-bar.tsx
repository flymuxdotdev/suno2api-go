import { useState } from 'react'
import { Coins, KeyRound, Power, PowerOff, Trash2, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Button } from '@/components/ui/button'
import { ConfirmDialog } from '@/components/confirm-dialog'
import { useAccountAction } from '../api'
import type { AccountAction } from '../lib/state'

type BulkBarProps = {
  ids: string[]
  onClear: () => void
}

/** Floats at the foot of the page while accounts are selected. */
export function BulkBar({ ids, onClear }: BulkBarProps) {
  const { t } = useTranslation()
  const run = useAccountAction()
  const [confirmDelete, setConfirmDelete] = useState(false)
  if (ids.length === 0) return null

  const go = (action: AccountAction) =>
    run.mutate(
      { action, ids },
      { onSuccess: () => action === 'delete' && onClear() }
    )

  return (
    <>
      <div className='pointer-events-none sticky bottom-4 z-20 flex justify-center'>
        <div className='pointer-events-auto flex flex-wrap items-center gap-1 rounded-xl border bg-popover px-2 py-1.5 shadow-lg'>
          <span className='px-2 text-sm'>
            {t('{{count}} selected', { count: ids.length })}
          </span>
          <Button
            variant='ghost'
            size='icon'
            className='size-7'
            aria-label={t('Clear selection')}
            onClick={onClear}
          >
            <X className='size-4' />
          </Button>
          <span className='mx-1 h-5 w-px bg-border' />
          <Button
            variant='ghost'
            size='sm'
            disabled={run.isPending}
            onClick={() => go('enable')}
          >
            <Power />
            {t('Enable')}
          </Button>
          <Button
            variant='ghost'
            size='sm'
            disabled={run.isPending}
            onClick={() => go('disable')}
          >
            <PowerOff />
            {t('Disable')}
          </Button>
          <Button
            variant='ghost'
            size='sm'
            disabled={run.isPending}
            onClick={() => go('refreshBilling')}
          >
            <Coins />
            {t('Refresh credits')}
          </Button>
          <Button
            variant='ghost'
            size='sm'
            disabled={run.isPending}
            onClick={() => go('refreshToken')}
          >
            <KeyRound />
            {t('Refresh token')}
          </Button>
          <Button
            variant='ghost'
            size='sm'
            className='text-destructive hover:text-destructive'
            disabled={run.isPending}
            onClick={() => setConfirmDelete(true)}
          >
            <Trash2 />
            {t('Delete')}
          </Button>
        </div>
      </div>
      <ConfirmDialog
        open={confirmDelete}
        onOpenChange={setConfirmDelete}
        destructive
        title={t('Delete accounts')}
        desc={t(
          '{{count}} accounts will be removed from the pool. Their usage history is kept.',
          { count: ids.length }
        )}
        confirmText={t('Delete')}
        isLoading={run.isPending}
        handleConfirm={() =>
          run.mutate(
            { action: 'delete', ids },
            {
              onSuccess: () => {
                setConfirmDelete(false)
                onClear()
              },
            }
          )
        }
      />
    </>
  )
}
