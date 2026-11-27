import { useState } from 'react'
import { msg } from '@/i18n/msg'
import { LayoutDashboard, RefreshCw } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useCan } from '@/lib/session'
import { cn } from '@/lib/utils'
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
  const can = useCan()
  const canReadUsage = can('usage:read')
  const [range, setRange] = useState<DashboardRange>('24h')
  const { data, isError, isFetching, refetch } = useDashboardStats(range, {
    enabled: canReadUsage,
  })

  return (
    <>
      <AppHeader />
      <SectionPage
        title={t('Dashboard')}
        actions={
          canReadUsage ? (
            <>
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
          ) : undefined
        }
      >
        {!canReadUsage ? (
          <div className='flex flex-col items-center justify-center gap-2 rounded-xl border border-dashed px-6 py-16 text-center'>
            <LayoutDashboard className='size-8 text-muted-foreground/60' />
            <p className='text-sm font-medium'>{t('Welcome to Suno2API')}</p>
            <p className='max-w-md text-sm text-muted-foreground'>
              {t(
                'Your account does not have permission to view dashboard statistics. Use the sidebar to open the pages you have access to.'
              )}
            </p>
          </div>
        ) : isError && !data ? (
          <div className='flex flex-col items-center justify-center gap-3 rounded-xl border border-dashed px-6 py-16 text-center'>
            <p className='text-sm text-muted-foreground'>
              {t('Could not load dashboard statistics.')}
            </p>
            <Button
              variant='outline'
              size='sm'
              disabled={isFetching}
              onClick={() => void refetch()}
            >
              <RefreshCw className={cn(isFetching && 'animate-spin')} />
              {t('Retry')}
            </Button>
          </div>
        ) : data ? (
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
