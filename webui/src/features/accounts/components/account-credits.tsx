import type { TFunction } from 'i18next'
import { Activity, RefreshCw } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useNumbers } from '@/lib/format'
import { useCan } from '@/lib/session'
import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import { useCheckAccountConnectivity, useRefreshBilling } from '../api'
import type { SunoAccount } from '../data/types'
import { useShortDate } from '../lib/hooks'
import { UsageBar } from './account-bits'

/**
 * Song credits left (large) with this month's usage, then visual credits,
 * downloads left and the next billing date (or, on the free plan, how
 * credits come back). Offers an explicit on-demand "Refresh usage" control
 * right inside the credits section; clicking the numbers opens full details.
 */
export function CreditsBlock({
  account,
  privacy,
  onOpenDetails,
}: {
  account: SunoAccount
  privacy?: boolean
  onOpenDetails: () => void
}) {
  const { t } = useTranslation()
  const can = useCan()
  const canUpdate = can('account:update')
  const fmt = useNumbers()
  const shortDate = useShortDate()
  const refresh = useRefreshBilling()
  const checkConn = useCheckAccountConnectivity()
  const billing = account.billing
  const disabled = account.status === 'disabled'
  const busy = refresh.isPending

  if (account.authType === 'v0') {
    const checking = checkConn.isPending
    return (
      <div className='space-y-1.5 text-xs'>
        <div className='flex min-w-0 items-center justify-between gap-2'>
          <span className='shrink-0 text-muted-foreground'>
            {t('Upstream URL')}
          </span>
          <span
            className='truncate font-mono text-[11px] text-foreground/85'
            title={privacy ? undefined : account.baseUrl}
          >
            {privacy ? t('Address hidden') : account.baseUrl || '—'}
          </span>
        </div>
        {canUpdate && (
          <button
            type='button'
            disabled={checking || disabled}
            onClick={() => checkConn.mutate(account.id)}
            className={cn(
              'flex w-full items-center justify-center gap-1.5 rounded-lg border border-dashed px-3 py-2 text-xs font-medium transition-colors',
              disabled
                ? 'cursor-not-allowed border-border/50 text-muted-foreground/60'
                : 'cursor-pointer border-border/80 bg-muted/20 text-muted-foreground hover:border-primary/40 hover:bg-muted/50 hover:text-foreground'
            )}
          >
            <Activity
              className={cn('size-3.5 shrink-0', checking && 'animate-pulse')}
            />
            <span>
              {checking
                ? t('Checking connectivity…')
                : disabled
                  ? t('Disabled')
                  : t('Test connectivity')}
            </span>
          </button>
        )}
      </div>
    )
  }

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
            {busy ? (
              <>
                <RefreshCw className='size-3.5 shrink-0 animate-spin' />
                <span>{t('Loading usage…')}</span>
              </>
            ) : (
              '—'
            )}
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

  const hours = billing.replenish
    ? Math.round(billing.replenish.intervalSecs / 3600)
    : 0

  return (
    <div className='space-y-1'>
      <div className='flex items-center justify-between gap-2'>
        <span className='text-xs text-muted-foreground'>
          {t('Song credits')}
        </span>
        {canUpdate && (
          <Button
            type='button'
            variant='ghost'
            size='sm'
            disabled={refresh.isPending || disabled}
            onClick={() => refresh.mutate(account.id)}
            className='h-6 gap-1 px-1.5 text-[11px] text-muted-foreground hover:text-foreground'
            title={disabled ? t('Disabled') : t('Refresh usage')}
          >
            <RefreshCw
              className={cn('size-3', refresh.isPending && 'animate-spin')}
            />
            {t('Refresh usage')}
          </Button>
        )}
      </div>
      <button
        type='button'
        onClick={onOpenDetails}
        title={t('Credit details')}
        className='-mx-1.5 block w-[calc(100%+0.75rem)] rounded-md px-1.5 py-1 text-start transition-colors hover:bg-muted/60'
      >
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
            {t('This month {{used}} / {{limit}}', {
              used: fmt.number(billing.monthlyUsage),
              limit: fmt.number(billing.monthlyLimit),
            })}
          </div>
        </div>
        <div className='mt-1.5 grid grid-cols-3 gap-2 text-[11px] text-muted-foreground'>
          <span>
            {t('Visual')}{' '}
            <span className='text-foreground/80 tabular-nums'>
              {fmt.number(billing.visualCredits)}
            </span>
          </span>
          <span className='text-center'>
            {t('Downloads')}{' '}
            <span className='text-foreground/80 tabular-nums'>
              {fmt.number(billing.downloadsRemaining)}
            </span>
          </span>
          <span className='text-end'>
            {billing.nextBillingAt ? (
              <>
                {t('Renews')}{' '}
                <span className='text-foreground/80 tabular-nums'>
                  {shortDate(billing.nextBillingAt)}
                </span>
              </>
            ) : billing.replenish ? (
              t('+{{credits}} every {{hours}} h', {
                credits: billing.replenish.credits,
                hours,
              })
            ) : null}
          </span>
        </div>
      </button>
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

/** Compact song-credits cell for the accounts table view. */
export function CreditsCell({
  account,
  t,
  number,
}: {
  account: SunoAccount
  t: TFunction
  number: (n: number) => string
}) {
  const can = useCan()
  const canUpdate = can('account:update')
  const refresh = useRefreshBilling()
  const checkConn = useCheckAccountConnectivity()
  const disabled = account.status === 'disabled'
  const busy = refresh.isPending

  if (account.authType === 'v0') {
    if (!canUpdate) {
      return <span className='text-xs text-muted-foreground'>—</span>
    }
    return (
      <Button
        type='button'
        variant='outline'
        size='sm'
        className='h-7 gap-1 px-2 text-xs'
        disabled={checkConn.isPending || disabled}
        onClick={() => checkConn.mutate(account.id)}
      >
        <Activity
          className={cn('size-3', checkConn.isPending && 'animate-pulse')}
        />
        {checkConn.isPending ? t('Checking…') : t('Test connectivity')}
      </Button>
    )
  }

  if (!account.billing) {
    if (!canUpdate) {
      return busy ? (
        <span className='inline-flex items-center gap-1 text-xs text-muted-foreground'>
          <RefreshCw className='size-3 animate-spin' />
          {t('Loading usage…')}
        </span>
      ) : (
        <span className='text-xs text-muted-foreground'>—</span>
      )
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
            {number(account.billing.monthlyUsage)}/
            {number(account.billing.monthlyLimit)}
          </span>
        </div>
        <UsageBar
          used={account.billing.monthlyUsage}
          limit={account.billing.monthlyLimit}
        />
      </div>
      {canUpdate && (
        <Button
          type='button'
          variant='ghost'
          size='icon'
          className='size-6 shrink-0 text-muted-foreground hover:text-foreground'
          disabled={refresh.isPending || disabled}
          onClick={() => refresh.mutate(account.id)}
          title={disabled ? t('Disabled') : t('Refresh usage')}
          aria-label={t('Refresh usage')}
        >
          <RefreshCw
            className={cn('size-3', refresh.isPending && 'animate-spin')}
          />
        </Button>
      )}
    </div>
  )
}
