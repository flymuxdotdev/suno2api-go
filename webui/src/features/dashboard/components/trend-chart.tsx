import { format } from 'date-fns'
import { dateLocale } from '@/i18n/languages'
import { TrendingUp } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import {
  Bar,
  CartesianGrid,
  ComposedChart,
  Legend,
  Line,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts'
import { TitledCard } from '@/components/titled-card'
import type { DashboardStats } from '../data/types'
import { tooltipStyle, useNumberFormat } from '../format'

const axis = {
  stroke: 'var(--muted-foreground)',
  fontSize: 12,
  tickLine: false,
  axisLine: false,
} as const

/** Tasks per bucket (succeeded and failed, stacked) and credits spent. */
export function TrendChart({ stats }: { stats: DashboardStats }) {
  const { t, i18n } = useTranslation()
  const fmt = useNumberFormat()
  const locale = dateLocale(i18n.resolvedLanguage)
  const hourly = stats.range === '24h'
  const tick = (ts: string) =>
    format(new Date(ts), hourly ? 'HH:mm' : 'MM-dd', { locale })

  return (
    <TitledCard
      icon={<TrendingUp />}
      title={t('Task trend')}
      description={hourly ? t('Tasks per hour') : t('Tasks per day')}
    >
      <div className='h-64 sm:h-80'>
        <ResponsiveContainer width='100%' height='100%'>
          <ComposedChart data={stats.trend} margin={{ left: -12, right: 0 }}>
            <CartesianGrid vertical={false} stroke='var(--border)' />
            <XAxis
              dataKey='ts'
              tickFormatter={tick}
              minTickGap={24}
              {...axis}
            />
            <YAxis
              yAxisId='tasks'
              direction='ltr'
              tickFormatter={fmt.compact}
              {...axis}
            />
            <YAxis
              yAxisId='credits'
              orientation='right'
              direction='ltr'
              tickFormatter={fmt.compact}
              {...axis}
            />
            <Tooltip
              {...tooltipStyle}
              labelFormatter={(ts) =>
                format(new Date(String(ts)), hourly ? 'PP HH:mm' : 'PP', {
                  locale,
                })
              }
              formatter={(value) => fmt.number(Number(value))}
            />
            <Legend
              iconType='circle'
              iconSize={8}
              wrapperStyle={{ fontSize: 12 }}
            />
            <Bar
              yAxisId='tasks'
              dataKey='succeeded'
              name={t('Succeeded')}
              stackId='tasks'
              fill='var(--chart-1)'
            />
            <Bar
              yAxisId='tasks'
              dataKey='failed'
              name={t('Failed')}
              stackId='tasks'
              fill='var(--chart-5)'
              radius={[3, 3, 0, 0]}
            />
            <Line
              yAxisId='credits'
              dataKey='credits'
              name={t('Credits')}
              type='monotone'
              stroke='var(--chart-3)'
              strokeWidth={2}
              dot={false}
            />
          </ComposedChart>
        </ResponsiveContainer>
      </div>
    </TitledCard>
  )
}
