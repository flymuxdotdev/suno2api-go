import type { ReactNode } from 'react'
import { msg } from '@/i18n/msg'
import { Radio, RefreshCw, Wallet } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useNumbers, useRelativeTime } from '@/lib/format'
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
import type { AccountTier, SunoAccount } from '../data/types'
import { useLongDate } from '../lib/hooks'
import { UsageBar } from './account-bits'

const PLAN_NAMES: Record<AccountTier, string> = {
  platinum: msg('Platinum plan'),
  premier: msg('Premier plan'),
  pro: msg('Pro plan'),
  paid: msg('Paid plan'),
  free: msg('Free plan'),
}

type CreditDetailsDialogProps = {
  account: SunoAccount
  open: boolean
  onClose: () => void
}

function Stat({
  label,
  big,
  children,
}: {
  label: string
  big?: boolean
  children: ReactNode
}) {
  return (
    <div className='space-y-1'>
      <div className='text-xs text-muted-foreground'>{label}</div>
      <div
        className={cn(
          'tabular-nums',
          big ? 'text-2xl font-semibold tracking-tight' : 'text-sm font-medium'
        )}
      >
        {children}
      </div>
    </div>
  )
}

/**
 * Everything Suno's subscription page shows for an account: plan and
 * billing period, song and visual credits, downloads left, the next
 * billing date, this month's usage and, on the free plan, the refill.
 */
export function CreditDetailsDialog({
  account,
  open,
  onClose,
}: CreditDetailsDialogProps) {
  const { t } = useTranslation()
  const fmt = useNumbers()
  const longDate = useLongDate()
  const relative = useRelativeTime()
  const refresh = useRefreshBilling()
  const billing = account.billing

  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className='sm:max-w-lg'>
        <DialogHeader>
          <div className='flex items-center gap-2 pe-8'>
            <DialogTitle className='flex min-w-0 flex-1 items-center gap-2'>
              <Wallet className='size-5 shrink-0' />
              <span className='truncate'>
                {t('{{name}} credits', { name: account.name })}
              </span>
            </DialogTitle>
            <Button
              variant='ghost'
              size='icon'
              className='size-8 shrink-0'
              disabled={refresh.isPending}
              onClick={() => refresh.mutate(account.id)}
              aria-label={t('Read again from Suno')}
              title={t('Read again from Suno')}
            >
              <RefreshCw className={cn(refresh.isPending && 'animate-spin')} />
            </Button>
          </div>
          <DialogDescription className='flex flex-wrap items-center gap-x-2'>
            {billing ? (
              <span className='inline-flex items-center gap-1 text-emerald-600 dark:text-emerald-400'>
                <Radio className='size-3.5' />
                {t('Live · {{when}}', { when: relative(billing.fetchedAt) })}
              </span>
            ) : (
              (account.billingError ?? t('No billing data yet'))
            )}
          </DialogDescription>
        </DialogHeader>

        {billing && (
          <div className='space-y-5 rounded-xl border bg-muted/20 p-5'>
            <div className='flex flex-wrap items-center gap-2'>
              <h3 className='text-lg font-semibold'>
                {t(PLAN_NAMES[account.tier])}
              </h3>
              {billing.isPastDue && (
                <Badge variant='destructive'>{t('Past due')}</Badge>
              )}
            </div>

            <div className='grid grid-cols-2 gap-x-6 gap-y-5'>
              <Stat label={t('Song credits remaining')} big>
                {fmt.number(billing.credits)}
              </Stat>
              <Stat label={t('Visual credits remaining')} big>
                {fmt.number(billing.visualCredits)}
              </Stat>
              <Stat label={t('Downloads remaining')} big>
                {fmt.number(billing.downloadsRemaining)}
              </Stat>
              <Stat label={t('Billing period')}>
                {billing.billingPeriod === 'year'
                  ? t('Year')
                  : billing.billingPeriod === 'month'
                    ? t('Month')
                    : t('Not billed')}
              </Stat>
              <Stat label={t('Next billing date')}>
                {billing.nextBillingAt ? longDate(billing.nextBillingAt) : '—'}
              </Stat>
              {billing.replenish && (
                <Stat label={t('Free refill')}>
                  {t('+{{credits}} every {{hours}} h', {
                    credits: billing.replenish.credits,
                    hours: Math.round(billing.replenish.intervalSecs / 3600),
                  })}
                </Stat>
              )}
            </div>

            <div className='space-y-2 border-t pt-4'>
              <div className='flex justify-between text-xs text-muted-foreground tabular-nums'>
                <span>{t('Song credits used this month')}</span>
                <span>
                  {fmt.number(billing.monthlyUsage)} /{' '}
                  {fmt.number(billing.monthlyLimit)}
                </span>
              </div>
              <UsageBar
                used={billing.monthlyUsage}
                limit={billing.monthlyLimit}
              />
            </div>
          </div>
        )}
      </DialogContent>
    </Dialog>
  )
}
