import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'
import type { SunoAccount } from '../data/types'
import { useAccountNumbers } from '../lib/hooks'

/**
 * Credits left (large), then this month's usage against the plan's limit and,
 * for free plans, how credits come back. Shows the billing error instead
 * when Suno's billing info could not be read.
 */
export function CreditsBlock({ account }: { account: SunoAccount }) {
  const { t } = useTranslation()
  const fmt = useAccountNumbers()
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
    <div className='flex items-end justify-between gap-3'>
      <div>
        <div className='text-xs text-muted-foreground'>{t('Credits left')}</div>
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
        <div>
          {t('This month {{used}} / {{limit}}', {
            used: fmt.number(billing.monthlyUsage),
            limit: fmt.number(billing.monthlyLimit),
          })}
        </div>
        {billing.replenish && (
          <div>
            {t('+{{credits}} every {{hours}} h', {
              credits: billing.replenish.credits,
              hours,
            })}
          </div>
        )}
      </div>
    </div>
  )
}
