import { Check, Clock, Loader2, Trash2, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useNumbers } from '@/lib/format'
import { cn } from '@/lib/utils'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'

export type VerifyResult = {
  id: string
  name: string
  status: 'pending' | 'verifying' | 'success' | 'failed'
  tier?: string
  credits?: number
  error?: string
}

type BatchVerifyDialogProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  verifying: boolean
  progress: { current: number; total: number }
  results: VerifyResult[]
  onCancel: () => void
  onDelete?: (id: string) => void
  onDeleteFailed?: () => void
  deleting?: boolean
}

export function BatchVerifyDialog({
  open,
  onOpenChange,
  verifying,
  progress,
  results,
  onCancel,
  onDelete,
  onDeleteFailed,
  deleting = false,
}: BatchVerifyDialogProps) {
  const { t } = useTranslation()
  const { number } = useNumbers()

  const successCount = results.filter((r) => r.status === 'success').length
  const failedCount = results.filter((r) => r.status === 'failed').length
  const pct =
    progress.total > 0
      ? Math.min(100, Math.round((progress.current / progress.total) * 100))
      : 0

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className='sm:max-w-lg'>
        <DialogHeader>
          <DialogTitle>{t('Batch verify accounts')}</DialogTitle>
        </DialogHeader>

        <div className='space-y-4 py-2'>
          {verifying && (
            <div className='space-y-2'>
              <div className='flex items-center justify-between text-sm'>
                <span>{t('Verification progress')}</span>
                <span className='tabular-nums'>
                  {progress.current} / {progress.total}
                </span>
              </div>
              <div className='h-2 w-full overflow-hidden rounded-full bg-secondary'>
                <div
                  className='h-full rounded-full bg-primary transition-all'
                  style={{ width: `${pct}%` }}
                />
              </div>
            </div>
          )}

          {results.length > 0 && (
            <div className='flex items-center justify-between text-sm font-medium'>
              <span>{t('Verification results')}</span>
              <span className='tabular-nums'>
                {t('Succeeded: {{succeeded}} / Failed: {{failed}}', {
                  succeeded: successCount,
                  failed: failedCount,
                })}
              </span>
            </div>
          )}

          {!verifying && failedCount > 0 && onDeleteFailed && (
            <Button
              type='button'
              variant='destructive'
              size='sm'
              className='w-full'
              disabled={deleting}
              onClick={onDeleteFailed}
            >
              <Trash2 className='size-3.5' />
              {deleting
                ? t('Deleting…')
                : t('Delete all failed ({{count}})', { count: failedCount })}
            </Button>
          )}

          {results.length > 0 && (
            <div className='max-h-[400px] space-y-1.5 overflow-y-auto rounded-md border p-2'>
              {results.map((result) => (
                <div
                  key={result.id}
                  className={cn(
                    'rounded-md p-2.5 text-sm',
                    result.status === 'success' &&
                      'bg-emerald-50 text-emerald-800 dark:bg-emerald-950/60 dark:text-emerald-300',
                    result.status === 'failed' &&
                      'bg-red-50 text-red-800 dark:bg-red-950/60 dark:text-red-300',
                    result.status === 'verifying' &&
                      'bg-blue-50 text-blue-800 dark:bg-blue-950/60 dark:text-blue-300',
                    result.status === 'pending' &&
                      'bg-muted/50 text-muted-foreground'
                  )}
                >
                  <div className='flex items-center justify-between gap-2'>
                    <div className='flex min-w-0 items-center gap-2'>
                      <span className='truncate font-medium'>
                        {result.name}
                      </span>
                      {result.status === 'success' && result.tier && (
                        <Badge
                          variant='outline'
                          className='shrink-0 text-[11px] uppercase'
                        >
                          {result.tier}
                        </Badge>
                      )}
                      {result.status === 'success' &&
                        result.credits !== undefined && (
                          <Badge
                            variant='secondary'
                            className='shrink-0 text-xs tabular-nums'
                          >
                            {t('{{credits}} credits', {
                              credits: number(result.credits),
                            })}
                          </Badge>
                        )}
                    </div>
                    <div className='flex shrink-0 items-center gap-2'>
                      {!verifying && result.status === 'failed' && onDelete && (
                        <button
                          type='button'
                          aria-label={t('Delete failed account')}
                          title={t('Delete failed account')}
                          disabled={deleting}
                          onClick={() => onDelete(result.id)}
                          className='cursor-pointer text-destructive hover:opacity-80 disabled:opacity-40'
                        >
                          <Trash2 className='size-3.5' />
                        </button>
                      )}
                      {result.status === 'success' && (
                        <Check className='size-4' />
                      )}
                      {result.status === 'failed' && <X className='size-4' />}
                      {result.status === 'verifying' && (
                        <Loader2 className='size-4 animate-spin' />
                      )}
                      {result.status === 'pending' && (
                        <Clock className='size-3.5' />
                      )}
                    </div>
                  </div>
                  {result.error && (
                    <div className='mt-1 text-xs break-words opacity-90'>
                      {t('Error: {{message}}', { message: result.error })}
                    </div>
                  )}
                </div>
              ))}
            </div>
          )}

          {verifying && (
            <p className='text-xs text-muted-foreground'>
              {t(
                'Verification runs concurrently in the background. You can close this window and reopen it anytime; failed accounts can be deleted once finished.'
              )}
            </p>
          )}
        </div>

        <DialogFooter>
          {verifying ? (
            <>
              <Button
                type='button'
                variant='outline'
                onClick={() => onOpenChange(false)}
              >
                {t('Run in background')}
              </Button>
              <Button type='button' variant='destructive' onClick={onCancel}>
                {t('Cancel verification')}
              </Button>
            </>
          ) : (
            <Button type='button' onClick={() => onOpenChange(false)}>
              {t('Close')}
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
