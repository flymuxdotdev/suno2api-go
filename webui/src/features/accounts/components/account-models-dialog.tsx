import { useEffect, useRef, useState } from 'react'
import { Boxes, Loader2, Play, Radio, RefreshCw } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useRelativeTime } from '@/lib/format'
import { useCan } from '@/lib/session'
import { cn } from '@/lib/utils'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { useRefreshBilling } from '../api'
import type { AccountModel, SunoAccount } from '../data/types'
import { AccountTestDialog } from './account-test-dialog'

type AccountModelsDialogProps = {
  account: SunoAccount
  open: boolean
  onClose: () => void
}

/**
 * The Suno models this account's plan lets it use, as kiro2api's model
 * list: one card per model with its description and a real-request test.
 */
export function AccountModelsDialog({
  account,
  open,
  onClose,
}: AccountModelsDialogProps) {
  const { t } = useTranslation()
  const can = useCan()
  const canUpdate = can('account:update')
  const relative = useRelativeTime()
  const refresh = useRefreshBilling()
  const fetchedAt = account.billing?.fetchedAt
  const [testModel, setTestModel] = useState<AccountModel | null>(null)
  const autoFetchedRef = useRef(false)

  useEffect(() => {
    if (!open) {
      autoFetchedRef.current = false
      return
    }
    if (
      canUpdate &&
      !autoFetchedRef.current &&
      account.models.length === 0 &&
      !refresh.isPending
    ) {
      autoFetchedRef.current = true
      refresh.mutate(account.id)
    }
  }, [open, canUpdate, account.id, account.models.length, refresh])

  return (
    <>
      <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
        <DialogContent className='flex max-h-[85vh] flex-col gap-0 p-0 sm:max-w-2xl'>
          <DialogHeader className='px-6 pt-6 pb-4'>
            <div className='flex items-center gap-2 pe-8'>
              <DialogTitle className='flex min-w-0 flex-1 items-center gap-2'>
                <Boxes className='size-5 shrink-0' />
                <span className='truncate'>
                  {t('{{name}} models', { name: account.name })}
                </span>
              </DialogTitle>
              {canUpdate && (
                <Button
                  variant='ghost'
                  size='icon'
                  className='size-8 shrink-0'
                  disabled={refresh.isPending}
                  onClick={() => refresh.mutate(account.id)}
                  aria-label={t('Read the models again')}
                  title={t('Read the models again')}
                >
                  <RefreshCw
                    className={cn(refresh.isPending && 'animate-spin')}
                  />
                </Button>
              )}
            </div>
            <DialogDescription className='flex flex-wrap items-center gap-x-2 gap-y-1'>
              <span>
                {t('Account {{name}}, {{count}} models', {
                  name: account.name,
                  count: account.models.length,
                })}
              </span>
              {fetchedAt && (
                <span className='inline-flex items-center gap-1 text-emerald-600 dark:text-emerald-400'>
                  <Radio className='size-3.5' />
                  {t('Live · {{when}}', { when: relative(fetchedAt) })}
                </span>
              )}
            </DialogDescription>
          </DialogHeader>

          <div className='min-h-0 flex-1 overflow-y-auto px-6 pb-6'>
            {account.models.length === 0 ? (
              refresh.isPending ? (
                <div className='flex flex-col items-center justify-center gap-2 rounded-xl border border-dashed py-10 text-center text-sm text-muted-foreground'>
                  <Loader2 className='size-5 animate-spin' />
                  <span>{t('Loading available models…')}</span>
                </div>
              ) : (
                <div className='flex flex-col items-center justify-center gap-3 rounded-xl border border-dashed px-4 py-10 text-center text-sm text-muted-foreground'>
                  <p>
                    {t('Not known yet: the billing info has not been read.')}
                  </p>
                  {account.billingError && (
                    <p className='max-w-md text-xs text-destructive'>
                      {account.billingError}
                    </p>
                  )}
                  {canUpdate && (
                    <Button
                      type='button'
                      variant='outline'
                      size='sm'
                      onClick={() => refresh.mutate(account.id)}
                    >
                      <RefreshCw />
                      {t('Refresh now')}
                    </Button>
                  )}
                </div>
              )
            ) : (
              <ul className='space-y-3'>
                {account.models.map((model) => (
                  <ModelCard
                    key={model.mv}
                    model={model}
                    onTest={canUpdate ? () => setTestModel(model) : undefined}
                  />
                ))}
              </ul>
            )}
          </div>
        </DialogContent>
      </Dialog>

      {canUpdate && (
        <AccountTestDialog
          account={account}
          model={testModel}
          open={testModel !== null}
          onClose={() => setTestModel(null)}
        />
      )}
    </>
  )
}

function ModelCard({
  model,
  onTest,
}: {
  model: AccountModel
  onTest?: () => void
}) {
  const { t } = useTranslation()

  return (
    <li className='rounded-xl border bg-muted/20 p-4'>
      <div className='flex items-start justify-between gap-3'>
        <div className='min-w-0'>
          <div className='flex flex-wrap items-center gap-2'>
            <span className='font-semibold'>{model.label}</span>
            {model.isDefault && (
              <Badge variant='secondary' className='px-1.5 py-0'>
                {t('Default')}
              </Badge>
            )}
          </div>
          <div className='font-mono text-xs text-muted-foreground'>
            {model.name}
            <span className='opacity-60'> · {model.mv}</span>
          </div>
        </div>
        {onTest && (
          <Button
            type='button'
            variant='outline'
            size='sm'
            className='shrink-0'
            onClick={onTest}
          >
            <Play />
            {t('Real test')}
          </Button>
        )}
      </div>
      <p className='mt-2 text-sm text-muted-foreground'>{model.description}</p>
    </li>
  )
}
