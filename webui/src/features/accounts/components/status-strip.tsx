import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'
import { Badge } from '@/components/ui/badge'
import { STATES, STATE_STYLES, type AccountState } from '../lib/state'
import { StateDot } from './account-bits'

type StatusStripProps = {
  counts: Record<AccountState, number>
  total: number
  value: AccountState | 'all'
  onChange: (value: AccountState | 'all') => void
  activeTasks?: number
  queuedTasks?: number
}

/**
 * The pool at a glance and the state filter in one row: all accounts, then
 * a count per state. Empty states are dimmed.
 */
export function StatusStrip({
  counts,
  total,
  value,
  onChange,
  activeTasks = 0,
  queuedTasks = 0,
}: StatusStripProps) {
  const { t } = useTranslation()
  const segment = (
    key: AccountState | 'all',
    label: string,
    count: number,
    dot?: AccountState
  ) => (
    <button
      key={key}
      type='button'
      aria-pressed={value === key}
      onClick={() => onChange(key)}
      className={cn(
        'inline-flex h-8 items-center gap-2 rounded-md border border-transparent px-2.5 text-sm transition-colors hover:bg-accent/60',
        value === key && 'border-primary/20 bg-accent font-medium'
      )}
    >
      {dot && (
        <span
          className={cn(
            'inline-flex rounded-full',
            count === 0 && 'opacity-35',
            // The chosen state's dot gets a ring.
            value === key &&
              'ring-2 ring-primary/30 ring-offset-1 ring-offset-accent'
          )}
        >
          <StateDot state={dot} />
        </span>
      )}
      <span className='tabular-nums'>{count}</span>
      <span className='text-muted-foreground'>{label}</span>
    </button>
  )

  return (
    <div
      role='group'
      aria-label={t('Filter by status')}
      className='flex flex-wrap items-center gap-1'
    >
      {segment('all', t('All'), total)}
      {STATES.map((state) =>
        segment(state, t(STATE_STYLES[state].label), counts[state], state)
      )}
      {(activeTasks > 0 || queuedTasks > 0) && (
        <div className='ms-auto flex flex-wrap items-center gap-1.5'>
          {activeTasks > 0 && (
            <Badge
              variant='outline'
              className='border-amber-500/30 bg-amber-500/10 px-2 py-0.5 text-xs text-amber-600 tabular-nums dark:text-amber-400'
              title={t('Generation tasks currently running across accounts')}
            >
              {t('In flight: {{count}}', { count: activeTasks })}
            </Badge>
          )}
          {queuedTasks > 0 && (
            <Badge
              variant='outline'
              className='border-amber-500/40 bg-amber-500/15 px-2 py-0.5 text-xs font-medium text-amber-700 tabular-nums dark:text-amber-300'
              title={t(
                'Unassigned generation tasks waiting for a free account slot'
              )}
            >
              {t('Queued: {{count}}', { count: queuedTasks })}
            </Badge>
          )}
        </div>
      )}
    </div>
  )
}
