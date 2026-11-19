import { useState } from 'react'
import { msg } from '@/i18n/msg'
import { RefreshCw } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { AppHeader } from '@/components/layout/app-header'
import { SectionPage } from '@/components/layout/section-page'
import { useDashboardStats } from './api'
import { KeyRanking } from './components/key-ranking'
import { KpiCards } from './components/kpi-cards'
import { ModelBreakdown } from './components/model-breakdown'
import { OperationChart } from './components/operation-chart'
import { TrendChart } from './components/trend-chart'
import type { DashboardRange } from './data/types'

const RANGES: { value: DashboardRange; label: string }[] = [
  { value: '24h', label: msg('24 hours') },
  { value: '7d', label: msg('7 days') },
  { value: '30d', label: msg('30 days') },
]

/** The console home: gateway traffic, Suno models, the account pool and keys. */
export function Dashboard() {
  const { t } = useTranslation()
  const [range, setRange] = useState<DashboardRange>('24h')
  const { data, isFetching, refetch } = useDashboardStats(range)

  return (
    <>
      <AppHeader />
      <SectionPage
        title={t('Dashboard')}
        actions={
          <>
            <Badge
              variant='outline'
              className='border-amber-500/30 bg-amber-500/10 text-amber-600 dark:text-amber-400'
              title={t(
                'The backend has no usage data yet; these numbers are made up.'
              )}
            >
              {t('Sample data')}
            </Badge>
            <Tabs
              value={range}
              onValueChange={(v) => setRange(v as DashboardRange)}
            >
              <TabsList>
                {RANGES.map((r) => (
                  <TabsTrigger key={r.value} value={r.value}>
                    {t(r.label)}
                  </TabsTrigger>
                ))}
              </TabsList>
            </Tabs>
            <Button
              variant='outline'
              size='icon'
              className='size-8'
              aria-label={t('Refresh')}
              onClick={() => void refetch()}
            >
              <RefreshCw
                className={cn('size-4', isFetching && 'animate-spin')}
              />
            </Button>
          </>
        }
      >
        {data ? (
          <div className='space-y-4'>
            <KpiCards stats={data} />
            <TrendChart stats={data} />
            <div className='grid gap-4 xl:grid-cols-2'>
              <OperationChart stats={data} />
              <KeyRanking stats={data} />
            </div>
            <ModelBreakdown stats={data} />
          </div>
        ) : (
          <div className='space-y-4'>
            <div className='grid grid-cols-2 gap-4 lg:grid-cols-5'>
              {Array.from({ length: 5 }, (_, i) => (
                <Skeleton key={i} className='h-28' />
              ))}
            </div>
            <Skeleton className='h-96' />
          </div>
        )}
      </SectionPage>
    </>
  )
}
