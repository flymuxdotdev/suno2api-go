import type { ReactNode } from 'react'
import { CircleCheck, Coins, ListMusic, Music, Server } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'
import { Badge } from '@/components/ui/badge'
import { Card } from '@/components/ui/card'
import type { DashboardStats } from '../data/types'
import { successRate, useNumberFormat } from '../format'

type KpiProps = {
  icon: ReactNode
  label: string
  value: ReactNode
  hint: ReactNode
  className?: string
}

function Kpi({ icon, label, value, hint, className }: KpiProps) {
  return (
    <Card className={cn('gap-2 px-4 py-4', className)}>
      <div className='flex items-center justify-between text-sm text-muted-foreground'>
        <span className='truncate'>{label}</span>
        <span className='[&>svg]:size-4'>{icon}</span>
      </div>
      <div className='text-2xl font-semibold tracking-tight tabular-nums'>
        {value}
      </div>
      <div className='flex min-h-5 flex-wrap items-center gap-1.5 text-xs text-muted-foreground'>
        {hint}
      </div>
    </Card>
  )
}

export function KpiCards({ stats }: { stats: DashboardStats }) {
  const { t } = useTranslation()
  const fmt = useNumberFormat()
  const { summary, pool } = stats

  return (
    <div className='grid grid-cols-2 gap-3 sm:gap-4 lg:grid-cols-5'>
      <Kpi
        icon={<ListMusic />}
        label={t('Tasks')}
        value={fmt.number(summary.tasks)}
        hint={
          summary.failed > 0 ? (
            <Badge variant='destructive' className='px-1.5 py-0'>
              {t('{{count}} failed', { count: summary.failed })}
            </Badge>
          ) : (
            t('No failures')
          )
        }
      />
      <Kpi
        icon={<CircleCheck />}
        label={t('Success rate')}
        value={fmt.percent(successRate(summary.tasks, summary.failed))}
        hint={t('Median time {{seconds}} s', { seconds: summary.p50Seconds })}
      />
      <Kpi
        icon={<Music />}
        label={t('Songs')}
        value={fmt.number(summary.songs)}
        hint={t('{{hours}} h of audio', {
          hours: fmt.number(Math.round(summary.songSeconds / 3600)),
        })}
      />
      <Kpi
        icon={<Coins />}
        label={t('Credits spent')}
        value={fmt.number(summary.credits)}
        hint={t('Billed by Suno')}
      />
      <Kpi
        // Two tiles per row below lg: the fifth fills its row.
        className='col-span-2 lg:col-span-1'
        icon={<Server />}
        label={t('Account pool')}
        value={
          <>
            {fmt.number(pool.active)}
            <span className='text-base font-normal text-muted-foreground'>
              {' '}
              / {fmt.number(pool.total)}
            </span>
          </>
        }
        hint={t('{{credits}} credits left', {
          credits: fmt.compact(pool.creditsLeft),
        })}
      />
    </div>
  )
}
