import { useTranslation } from 'react-i18next'
import { useNumbers } from '@/lib/format'
import { cn } from '@/lib/utils'
import type { SunoAccount } from '../data/types'
import { useShortDate } from '../lib/hooks'

/**
 * Song credits left (large) with this month's usage, then visual credits,
 * downloads left and the next billing date (or, on the free plan, how
 * credits come back). Shows the billing error instead when Suno's billing
 * info could not be read. Clicking opens the full credit details.
 */
export function CreditsBlock({
  account,
  onOpenDetails,
}: {
  account: SunoAccount
  onOpenDetails: () => void
}) {
  const { t } = useTranslation()
  const fmt = useNumbers()
  const shortDate = useShortDate()
  const billing = account.billing

  if (!billing) {
    return (
      <div className='text-xs'>
        <div className='text-muted-foreground'>{t('Credits')}</div>
        <div
          className={cn(
            'mt-0.5',
            account.billingError
              ? 'text-red-600 dark:text-red-400'
              : 'text-muted-foreground'
          )}
        >
          {account.billingError ?? t('No billing data yet')}
        </div>
      </div>
    )
  }

  const hours = billing.replenish
    ? Math.round(billing.replenish.intervalSecs / 3600)
    : 0
  return (
    <button
      type='button'
      onClick={onOpenDetails}
      title={t('Credit details')}
      className='-mx-1.5 block w-[calc(100%+0.75rem)] rounded-md px-1.5 py-1 text-start transition-colors hover:bg-muted/60'
    >
      <div className='flex items-end justify-between gap-3'>
        <div>
          <div className='text-xs text-muted-foreground'>
            {t('Song credits')}
          </div>
          <div
            className={cn(
              'text-xl font-semibold tracking-tight tabular-nums',
              billing.credits <= 0
                ? 'text-amber-600 dark:text-amber-400'
                : 'text-emerald-600 dark:text-emerald-400'
            )}
          >
            {fmt.number(billing.credits)}
          </div>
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
  )
}
