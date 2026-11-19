import { Cpu } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Cell, Pie, PieChart, ResponsiveContainer, Tooltip } from 'recharts'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { TitledCard } from '@/components/titled-card'
import type { DashboardStats } from '../data/types'
import { successRate, tooltipStyle, useNumberFormat } from '../format'

const PALETTE = [
  'var(--chart-1)',
  'var(--chart-2)',
  'var(--chart-3)',
  'var(--chart-4)',
  'var(--chart-5)',
  'var(--muted-foreground)',
]

/** Tasks by Suno model: a donut and a table. */
export function ModelBreakdown({ stats }: { stats: DashboardStats }) {
  const { t } = useTranslation()
  const fmt = useNumberFormat()
  const models = [...stats.models].sort((a, b) => b.tasks - a.tasks)

  return (
    <TitledCard
      icon={<Cpu />}
      title={t('By model')}
      description={t('Tasks per Suno model version')}
    >
      <div className='grid items-center gap-4 sm:grid-cols-[10rem_1fr] lg:grid-cols-[12rem_1fr] lg:gap-8'>
        <div className='mx-auto size-40 lg:size-48'>
          <ResponsiveContainer width='100%' height='100%'>
            <PieChart>
              <Pie
                data={models}
                dataKey='tasks'
                nameKey='model'
                innerRadius='58%'
                outerRadius='100%'
                paddingAngle={2}
                stroke='none'
              >
                {models.map((m, i) => (
                  <Cell key={m.model} fill={PALETTE[i % PALETTE.length]} />
                ))}
              </Pie>
              <Tooltip
                {...tooltipStyle}
                formatter={(value) => fmt.number(Number(value))}
              />
            </PieChart>
          </ResponsiveContainer>
        </div>
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>{t('Model')}</TableHead>
              <TableHead className='text-end'>{t('Tasks')}</TableHead>
              <TableHead className='text-end'>{t('Songs')}</TableHead>
              <TableHead className='text-end'>{t('Credits')}</TableHead>
              <TableHead className='text-end'>{t('Success')}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {models.map((m, i) => (
              <TableRow key={m.model}>
                <TableCell className='font-mono text-xs'>
                  <span
                    className='me-2 inline-block size-2 rounded-full align-middle'
                    style={{ background: PALETTE[i % PALETTE.length] }}
                  />
                  {m.model}
                </TableCell>
                <TableCell className='text-end tabular-nums'>
                  {fmt.number(m.tasks)}
                </TableCell>
                <TableCell className='text-end tabular-nums'>
                  {fmt.number(m.songs)}
                </TableCell>
                <TableCell className='text-end tabular-nums'>
                  {fmt.number(m.credits)}
                </TableCell>
                <TableCell className='text-end tabular-nums'>
                  {fmt.percent(successRate(m.tasks, m.failed))}
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </div>
    </TitledCard>
  )
}
