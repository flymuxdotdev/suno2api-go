import type { ReactNode } from 'react'
import { cn } from '@/lib/utils'

type AuthHeaderProps = {
  title: ReactNode
  description?: ReactNode
  className?: string
}

/** The page title and lead text at the top of every auth screen. */
export function AuthHeader(props: AuthHeaderProps) {
  return (
    <div className={cn('flex flex-col gap-2', props.className)}>
      <h1 className='font-display text-[28px] leading-[1.15] font-semibold tracking-[-0.03em] text-foreground md:text-[32px]'>
        {props.title}
      </h1>
      {props.description && (
        <p className='text-sm leading-6 text-muted-foreground'>
          {props.description}
        </p>
      )}
    </div>
  )
}
