import { ArrowRight } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import type { UsageLog } from '../data/types'
import { ERROR_LABELS, outcomeDot } from '../lib/labels'

/**
 * The accounts a call went through, as kiro2api's failover cell: one chip
 * per attempt, its dot coloured by how it ended, the last one in bold.
 */
export function AttemptChain({ log }: { log: UsageLog }) {
  const { t } = useTranslation()
  if (log.attempts.length === 0)
    return <span className='text-xs text-muted-foreground'>—</span>

  return (
    <div className='flex flex-wrap items-center gap-1'>
      {log.attempts.map((a, i) => (
        <span key={a.n} className='inline-flex items-center gap-1'>
          {i > 0 && (
            <ArrowRight className='size-3 shrink-0 text-muted-foreground' />
          )}
          <Tooltip>
            <TooltipTrigger asChild>
              <span
                className={cn(
                  'inline-flex items-center gap-1.5 rounded-md border px-1.5 py-0.5 text-xs whitespace-nowrap',
                  i === log.attempts.length - 1
                    ? 'font-medium'
                    : 'text-muted-foreground'
                )}
              >
                <span
                  className={cn('size-1.5 rounded-full', outcomeDot(a.outcome))}
                />
                {a.accountName}
              </span>
            </TooltipTrigger>
            <TooltipContent>
              {t('Attempt {{n}}', { n: a.n })} ·{' '}
              {a.outcome === 'success'
                ? t('Succeeded')
                : t(ERROR_LABELS[a.outcome] ?? a.outcome)}
              {a.httpStatus !== null && ` · HTTP ${a.httpStatus}`}
            </TooltipContent>
          </Tooltip>
        </span>
      ))}
    </div>
  )
}
