import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'
import { STATES, STATE_STYLES, type AccountState } from '../lib/state'
import { StateDot } from './account-bits'

type StatusStripProps = {
  counts: Record<AccountState, number>
  total: number
  value: AccountState | 'all'
  onChange: (value: AccountState | 'all') => void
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
        'inline-flex h-8 items-center gap-2 rounded-md border border-transparent px-2.5 text-sm transition-colors hover:bg-accent',
        value === key && 'border-primary/20 bg-accent font-medium'
      )}
    >
      {dot && (
        <span className={cn(count === 0 && 'opacity-30')}>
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
      className='flex flex-wrap items-center gap-1 rounded-lg border bg-card p-1'
    >
      {segment('all', t('All'), total)}
      {STATES.map((state) =>
        segment(state, t(STATE_STYLES[state].label), counts[state], state)
      )}
    </div>
  )
}
