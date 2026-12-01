import { useState } from 'react'
import {
  Coins,
  KeyRound,
  Loader2,
  Power,
  PowerOff,
  ShieldCheck,
  Trash2,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useCan } from '@/lib/session'
import { Button } from '@/components/ui/button'
import { BulkActionBar } from '@/components/bulk-action-bar'
import { ConfirmDialog } from '@/components/confirm-dialog'
import { useAccountAction } from '../api'
import type { AccountAction } from '../lib/state'

type BulkBarProps = {
  ids: string[]
  onClear: () => void
  onVerify?: () => void
  verifying?: boolean
  verifyProgress?: { current: number; total: number }
}

/** Floats at the foot of the page while accounts are selected. */
export function BulkBar({
  ids,
  onClear,
  onVerify,
  verifying = false,
  verifyProgress,
}: BulkBarProps) {
  const { t } = useTranslation()
  const can = useCan()
  const canUpdate = can('account:update')
  const canDelete = can('account:delete')
  const run = useAccountAction()
  const [confirmDelete, setConfirmDelete] = useState(false)

  if (!canUpdate && !canDelete) return null

  const go = (action: AccountAction) =>
    run.mutate(
      { action, ids },
      { onSuccess: () => action === 'delete' && onClear() }
    )

  return (
    <>
      <BulkActionBar count={ids.length} onClear={onClear}>
        {canUpdate && (
          <>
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
            {onVerify && (
              <Button
                variant='ghost'
                size='sm'
                disabled={run.isPending}
                onClick={onVerify}
              >
                {verifying ? (
                  <Loader2 className='animate-spin' />
                ) : (
                  <ShieldCheck />
                )}
                {verifying && verifyProgress
                  ? t('Verifying {{current}}/{{total}}', {
                      current: verifyProgress.current,
                      total: verifyProgress.total,
                    })
                  : t('Verify')}
              </Button>
            )}
          </>
        )}
        {canDelete && (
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
        )}
      </BulkActionBar>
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
