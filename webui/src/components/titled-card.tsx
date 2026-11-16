import type { ReactNode } from 'react'
import { cn } from '@/lib/utils'
import { Card } from '@/components/ui/card'

type TitledCardProps = {
  icon: ReactNode
  title: ReactNode
  description?: ReactNode
  /** Shown at the end of the header, e.g. a button. */
  action?: ReactNode
  /** The card body. Without it the card is just its header row. */
  children?: ReactNode
  className?: string
}

/**
 * A card whose header carries a tinted icon, a title and a description, with
 * the body ruled off below it. The layout of the profile page.
 */
export function TitledCard({
  icon,
  title,
  description,
  action,
  children,
  className,
}: TitledCardProps) {
  return (
    <Card className={cn('gap-0 overflow-hidden py-0', className)}>
      <div
        className={cn(
          'flex flex-wrap items-center gap-3 px-4 py-3.5 sm:px-5',
          children != null && 'border-b'
        )}
      >
        <span className='flex size-9 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary [&>svg]:size-4.5'>
          {icon}
        </span>
        <div className='min-w-0 flex-1 space-y-1'>
          <h2 className='flex flex-wrap items-center gap-2 leading-tight font-semibold'>
            {title}
          </h2>
          {description != null && (
            <p className='text-sm text-muted-foreground'>{description}</p>
          )}
        </div>
        {action}
      </div>
      {children != null && <div className='p-4 sm:p-5'>{children}</div>}
    </Card>
  )
}
