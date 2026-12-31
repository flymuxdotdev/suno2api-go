import { cn } from '@/lib/utils'

type MainProps = React.HTMLAttributes<HTMLElement> & {
  fixed?: boolean
  /**
   * Full width (the default, as in flymux). `false` caps the content at
   * 80rem and centres it on very wide screens.
   */
  fluid?: boolean
  ref?: React.Ref<HTMLElement>
}

export function Main({ fixed, className, fluid = true, ...props }: MainProps) {
  return (
    <main
      data-layout={fixed ? 'fixed' : 'auto'}
      className={cn(
        // Page gutter: 16px on phones, 24px from sm, 28px from lg (see Header).
        'min-h-0 flex-1 px-4 py-6 sm:px-6 lg:px-7',

        // Fixed pages manage scrolling inside their own list/table; other pages
        // scroll within Main so the HeaderBar above stays fixed.
        fixed ? 'flex flex-col overflow-hidden' : 'overflow-y-auto',

        // If layout is not fluid, set the max-width
        !fluid &&
          '@7xl/content:mx-auto @7xl/content:w-full @7xl/content:max-w-7xl',
        className
      )}
      {...props}
    />
  )
}
