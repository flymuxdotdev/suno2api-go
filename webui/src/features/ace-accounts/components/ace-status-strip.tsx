import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'
import {
  ACE_STATES,
  ACE_STATE_STYLES,
  type AceAccountState,
} from '../types'
import { AceStateDot } from './ace-account-bits'

type AceStatusStripProps = {
  counts: Record<AceAccountState, number>
  total: number
  value: AceAccountState | 'all'
  onChange: (value: AceAccountState | 'all') => void
}

export function AceStatusStrip({
  counts,
  total,
  value,
  onChange,
}: AceStatusStripProps) {
  const { t } = useTranslation()
  const segment = (
    key: AceAccountState | 'all',
    label: string,
    count: number,
    dot?: AceAccountState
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
            value === key &&
              'ring-2 ring-primary/30 ring-offset-1 ring-offset-accent'
          )}
        >
          <AceStateDot state={dot} />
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
      {ACE_STATES.map((state) =>
        segment(state, t(ACE_STATE_STYLES[state].label), counts[state], state)
      )}
    </div>
  )
}
