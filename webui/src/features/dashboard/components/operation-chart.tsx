import { msg } from '@/i18n/msg'
import { Layers } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import {
  Bar,
  BarChart,
  CartesianGrid,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts'
import { TitledCard } from '@/components/titled-card'
import type { DashboardStats, SunoOperation } from '../data/types'
import { tooltipStyle, useNumberFormat } from '../format'

const OPERATION_LABELS: Record<SunoOperation, string> = {
  generate: msg('Generate'),
  extend: msg('Extend'),
  cover: msg('Cover'),
  remaster: msg('Remaster'),
  stems: msg('Stems'),
  lyrics: msg('Lyrics'),
  export: msg('Export'),
}

/** Tasks by kind of Suno operation, failed ones stacked on the end. */
export function OperationChart({ stats }: { stats: DashboardStats }) {
  const { t } = useTranslation()
  const fmt = useNumberFormat()
  const data = [...stats.operations]
    .sort((a, b) => b.tasks - a.tasks)
    .map((o) => ({
      name: t(OPERATION_LABELS[o.operation]),
      succeeded: o.tasks - o.failed,
      failed: o.failed,
    }))

  return (
    <TitledCard
      icon={<Layers />}
      title={t('By operation')}
      description={t('Generate, extend, cover, stems and more')}
    >
      <div className='h-80'>
        <ResponsiveContainer width='100%' height='100%'>
          <BarChart
            data={data}
            layout='vertical'
            margin={{ left: 0, right: 8 }}
          >
            <CartesianGrid horizontal={false} stroke='var(--border)' />
            <XAxis
              type='number'
              tickFormatter={fmt.compact}
              stroke='var(--muted-foreground)'
              fontSize={12}
              tickLine={false}
              axisLine={false}
            />
            <YAxis
              type='category'
              dataKey='name'
              width={64}
              stroke='var(--muted-foreground)'
              fontSize={12}
              tickLine={false}
              axisLine={false}
            />
            <Tooltip
              {...tooltipStyle}
              formatter={(value) => fmt.number(Number(value))}
            />
            <Bar
              dataKey='succeeded'
              name={t('Succeeded')}
              stackId='ops'
              fill='var(--chart-2)'
            />
            <Bar
              dataKey='failed'
              name={t('Failed')}
              stackId='ops'
              fill='var(--chart-5)'
              radius={[0, 3, 3, 0]}
            />
          </BarChart>
        </ResponsiveContainer>
      </div>
    </TitledCard>
  )
}
