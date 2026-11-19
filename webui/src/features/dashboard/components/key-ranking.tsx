import { KeyRound } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { TitledCard } from '@/components/titled-card'
import type { DashboardStats } from '../data/types'
import { useNumberFormat } from '../format'

type Row = {
  id: string
  name: string
  tasks: number
  failed: number
  songs: number
  credits: number
  /** The summed "N other keys" row. */
  muted?: boolean
}

/**
 * The busiest client keys as a ranked bar list (succeeded, then failed in
 * red), with the rest summed in one row so the card keeps its height however
 * many keys there are. Songs and credits are in the hover detail.
 */
export function KeyRanking({ stats }: { stats: DashboardStats }) {
  const { t } = useTranslation()
  const fmt = useNumberFormat()
  const { top, others } = stats.keys
  const rows: Row[] = [...top]
  if (others) {
    rows.push({
      id: '__others__',
      name: t('{{count}} other keys', { count: others.count }),
      ...others,
      muted: true,
    })
  }
  const total = rows.reduce((n, r) => n + r.tasks, 0) || 1
  // Bars are scaled to the longest one so the ranking reads clearly.
  const longest = Math.max(1, ...rows.map((r) => r.tasks))

  return (
    <TitledCard
      icon={<KeyRound />}
      title={t('By API key')}
      description={t('Busiest client keys calling the gateway')}
    >
      {rows.length === 0 ? (
        <p className='py-8 text-center text-sm text-muted-foreground'>
          {t('No calls in this range.')}
        </p>
      ) : (
        <ul className='space-y-1'>
          {rows.map((r) => (
            <li key={r.id}>
              <Tooltip>
                <TooltipTrigger asChild>
                  <div
                    tabIndex={0}
                    // Phones: name and count on one line, the bar below.
                    // Wider: name, bar, count in one row.
                    className='grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 gap-y-1 rounded-md px-2 py-1.5 text-sm outline-none hover:bg-muted/60 focus-visible:bg-muted/60 sm:grid-cols-[minmax(0,11rem)_1fr_auto]'
                  >
                    <span
                      className={cn(
                        'col-start-1 row-start-1 truncate',
                        r.muted ? 'text-muted-foreground' : 'font-medium'
                      )}
                    >
                      {r.name}
                    </span>
                    <div className='col-span-2 row-start-2 flex h-2.5 overflow-hidden rounded-full bg-muted sm:col-span-1 sm:col-start-2 sm:row-start-1'>
                      <div
                        className={cn(
                          'h-full',
                          r.muted ? 'bg-muted-foreground/40' : 'bg-chart-2'
                        )}
                        style={{
                          width: `${((r.tasks - r.failed) / longest) * 100}%`,
                        }}
                      />
                      <div
                        className='h-full bg-chart-5'
                        style={{ width: `${(r.failed / longest) * 100}%` }}
                      />
                    </div>
                    <span className='col-start-2 row-start-1 text-end text-xs text-muted-foreground tabular-nums sm:col-start-3 sm:w-24'>
                      <span className='text-sm text-foreground'>
                        {fmt.number(r.tasks)}
                      </span>
                      {' · '}
                      {fmt.percent(r.tasks / total)}
                    </span>
                  </div>
                </TooltipTrigger>
                <TooltipContent side='top' align='end'>
                  <dl className='grid grid-cols-[auto_auto] gap-x-4 gap-y-0.5 tabular-nums'>
                    <dt>{t('Tasks')}</dt>
                    <dd className='text-end'>{fmt.number(r.tasks)}</dd>
                    <dt>{t('Failed')}</dt>
                    <dd className='text-end'>{fmt.number(r.failed)}</dd>
                    <dt>{t('Songs')}</dt>
                    <dd className='text-end'>{fmt.number(r.songs)}</dd>
                    <dt>{t('Credits')}</dt>
                    <dd className='text-end'>{fmt.number(r.credits)}</dd>
                  </dl>
                </TooltipContent>
              </Tooltip>
            </li>
          ))}
        </ul>
      )}
    </TitledCard>
  )
}
