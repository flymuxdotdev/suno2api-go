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
      <h1 className='text-[32px] leading-[1.1] font-semibold tracking-[-0.04em] text-foreground md:text-[36px]'>
        {props.title}
      </h1>
      {props.description && (
        <p className='text-[15px] leading-6 text-muted-foreground'>
          {props.description}
        </p>
      )}
    </div>
  )
}
