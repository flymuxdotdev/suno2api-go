import type { TFunction } from 'i18next'
import { RefreshCw } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useNumbers } from '@/lib/format'
import { useCan } from '@/lib/session'
import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import { useRefreshAceAccountBilling } from '../api'
import type { AceAccount } from '../types'
import { AceUsageBar } from './ace-account-bits'

function formatUploadSeconds(sec: number): string {
  if (sec <= 0) return '0s'
  if (sec < 60) return `${sec}s`
  const m = Math.floor(sec / 60)
  const s = sec % 60
  return s > 0 ? `${m}m${s}s` : `${m}m`
}

export function AceCreditsBlock({ account }: { account: AceAccount }) {
  const { t } = useTranslation()
  const can = useCan()
  const canUpdate = can('account:update')
  const fmt = useNumbers()
  const refresh = useRefreshAceAccountBilling()
  const billing = account.billing
  const disabled = account.status === 'disabled'
  const busy = refresh.isPending

  if (!billing) {
    return (
      <div className='space-y-1.5 text-xs'>
        <div className='flex items-center justify-between gap-2'>
          <span className='text-muted-foreground'>{t('Song credits')}</span>
        </div>
        {canUpdate ? (
          <button
            type='button'
            disabled={busy || disabled}
            onClick={() => refresh.mutate(account.id)}
            className={cn(
              'flex w-full items-center justify-center gap-1.5 rounded-lg border border-dashed px-3 py-2.5 text-xs font-medium transition-colors',
              disabled
                ? 'cursor-not-allowed border-border/50 text-muted-foreground/60'
                : 'cursor-pointer border-border/80 bg-muted/20 text-muted-foreground hover:border-primary/40 hover:bg-muted/50 hover:text-foreground'
            )}
          >
            <RefreshCw
              className={cn('size-3.5 shrink-0', busy && 'animate-spin')}
            />
            <span>
              {busy
                ? t('Loading usage…')
                : disabled
                  ? t('Disabled')
                  : t('Click to load usage')}
            </span>
          </button>
        ) : (
          <div className='flex items-center justify-center gap-1.5 rounded-lg border border-dashed border-border/50 px-3 py-2.5 text-center text-xs text-muted-foreground'>
            —
          </div>
        )}
        {account.billingError && (
          <div
            className='truncate text-[11px] text-destructive'
            title={account.billingError}
          >
            {account.billingError}
          </div>
        )}
      </div>
    )
  }

  return (
    <div className='space-y-1.5'>
      <div className='flex items-center justify-between gap-2'>
        <span className='text-xs text-muted-foreground'>
          {t('Song credits')}
        </span>
        {canUpdate && (
          <Button
            type='button'
            variant='ghost'
            size='sm'
            disabled={busy || disabled}
            onClick={() => refresh.mutate(account.id)}
            className='h-6 gap-1 px-1.5 text-[11px] text-muted-foreground hover:text-foreground'
            title={disabled ? t('Disabled') : t('Refresh usage')}
          >
            <RefreshCw className={cn('size-3', busy && 'animate-spin')} />
            {t('Refresh usage')}
          </Button>
        )}
      </div>
      <div className='flex items-end justify-between gap-3'>
        <div
          className={cn(
            'text-xl leading-none font-semibold tracking-tight tabular-nums',
            billing.credits <= 0
              ? 'text-amber-600 dark:text-amber-400'
              : 'text-emerald-600 dark:text-emerald-400'
          )}
        >
          {fmt.number(billing.credits)}
        </div>
        <div className='text-end text-xs text-muted-foreground tabular-nums'>
          {t('Uploads {{used}} / {{limit}}', {
            used: formatUploadSeconds(billing.uploadsUsedSec),
            limit: formatUploadSeconds(billing.uploadsLimitSec),
          })}
        </div>
      </div>
      {billing.uploadsLimitSec > 0 && (
        <AceUsageBar
          used={billing.uploadsUsedSec}
          limit={billing.uploadsLimitSec}
        />
      )}
      {account.billingError && (
        <div
          className='truncate text-[11px] text-destructive'
          title={account.billingError}
        >
          {account.billingError}
        </div>
      )}
    </div>
  )
}

export function AceCreditsCell({
  account,
  t,
  number,
}: {
  account: AceAccount
  t: TFunction
  number: (n: number) => string
}) {
  const can = useCan()
  const canUpdate = can('account:update')
  const refresh = useRefreshAceAccountBilling()
  const disabled = account.status === 'disabled'
  const busy = refresh.isPending

  if (!account.billing) {
    if (!canUpdate) {
      return <span className='text-xs text-muted-foreground'>—</span>
    }
    return (
      <Button
        type='button'
        variant='outline'
        size='sm'
        className='h-7 gap-1 px-2 text-xs'
        disabled={busy || disabled}
        onClick={() => refresh.mutate(account.id)}
        title={account.billingError ?? t('Refresh usage')}
      >
        <RefreshCw className={cn('size-3', busy && 'animate-spin')} />
        {busy ? t('Loading usage…') : t('Refresh usage')}
      </Button>
    )
  }

  return (
    <div className='flex items-center gap-1.5'>
      <div className='w-28 space-y-1'>
        <div className='flex justify-between text-xs tabular-nums'>
          <span className='font-medium'>{number(account.billing.credits)}</span>
          <span className='text-muted-foreground'>
            {formatUploadSeconds(account.billing.uploadsUsedSec)}/
            {formatUploadSeconds(account.billing.uploadsLimitSec)}
          </span>
        </div>
        {account.billing.uploadsLimitSec > 0 && (
          <AceUsageBar
            used={account.billing.uploadsUsedSec}
            limit={account.billing.uploadsLimitSec}
          />
        )}
      </div>
      {canUpdate && (
        <Button
          type='button'
          variant='ghost'
          size='icon'
          className='size-6 shrink-0 text-muted-foreground hover:text-foreground'
          disabled={busy || disabled}
          onClick={() => refresh.mutate(account.id)}
          title={disabled ? t('Disabled') : t('Refresh usage')}
          aria-label={t('Refresh usage')}
        >
          <RefreshCw className={cn('size-3', busy && 'animate-spin')} />
        </Button>
      )}
    </div>
  )
}
