import type { ReactNode } from 'react'
import { X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Button } from '@/components/ui/button'
import { PageFloating } from '@/components/layout/section-page'

type BulkActionBarProps = {
  /** How many rows are selected; the bar hides at 0. */
  count: number
  onClear: () => void
  /** The actions, as ghost buttons; destructive ones last. */
  children: ReactNode
}

/** Floats at the foot of the page while rows are selected. */
export function BulkActionBar({
  count,
  onClear,
  children,
}: BulkActionBarProps) {
  const { t } = useTranslation()
  if (count === 0) return null
  return (
    <PageFloating>
      <div className='pointer-events-auto flex flex-wrap items-center gap-1 rounded-xl border bg-popover px-2 py-1.5 shadow-lg'>
        <span className='px-2 text-sm'>
          {t('{{count}} selected', { count })}
        </span>
        <Button
          variant='ghost'
          size='icon'
          className='size-7'
          aria-label={t('Clear selection')}
          onClick={onClear}
        >
          <X className='size-4' />
        </Button>
        <span className='mx-1 h-5 w-px bg-border' />
        {children}
      </div>
    </PageFloating>
  )
}
