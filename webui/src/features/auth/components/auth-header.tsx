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
    <div className={cn('flex flex-col gap-1.5', props.className)}>
      <h1 className='font-display text-2xl leading-tight font-semibold tracking-tight text-foreground'>
        {props.title}
      </h1>
      {props.description && (
        <p className='text-sm leading-relaxed text-muted-foreground'>
          {props.description}
        </p>
      )}
    </div>
  )
}
