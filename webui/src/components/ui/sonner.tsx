import type { CSSProperties } from 'react'
import {
  CircleCheckIcon,
  InfoIcon,
  Loader2Icon,
  OctagonXIcon,
  TriangleAlertIcon,
} from 'lucide-react'
import { Toaster as Sonner, type ToasterProps } from 'sonner'
import { useTheme } from '@/context/theme-provider'

export function Toaster({
  position = 'top-right',
  style,
  toastOptions,
  ...props
}: ToasterProps) {
  const { resolvedTheme } = useTheme()

  return (
    <Sonner
      theme={resolvedTheme}
      position={position}
      richColors
      className='toaster group [&_div[data-content]]:w-full'
      icons={{
        success: <CircleCheckIcon className='size-4' />,
        info: <InfoIcon className='size-4 text-muted-foreground' />,
        warning: <TriangleAlertIcon className='size-4 text-accent-gold' />,
        error: <OctagonXIcon className='size-4 text-destructive' />,
        loading: (
          <Loader2Icon className='size-4 animate-spin text-muted-foreground' />
        ),
      }}
      style={
        {
          '--normal-bg': 'var(--toast-surface)',
          '--normal-bg-hover': 'var(--surface-hover)',
          '--normal-text': 'var(--foreground)',
          '--normal-border': 'var(--border)',
          '--normal-border-hover': 'var(--border)',
          '--success-bg':
            'color-mix(in oklab, var(--task-success) 10%, var(--toast-surface))',
          '--success-border':
            'color-mix(in oklab, var(--task-success) 28%, var(--toast-surface))',
          '--success-text': 'var(--task-success)',
          '--error-bg':
            'color-mix(in oklab, var(--destructive) 10%, var(--toast-surface))',
          '--error-border':
            'color-mix(in oklab, var(--destructive) 30%, var(--toast-surface))',
          '--error-text': 'var(--destructive)',
          '--warning-bg':
            'color-mix(in oklab, var(--accent-gold) 10%, var(--toast-surface))',
          '--warning-border':
            'color-mix(in oklab, var(--accent-gold) 30%, var(--toast-surface))',
          '--warning-text': 'var(--accent-gold)',
          '--info-bg': 'var(--toast-surface)',
          '--info-border': 'var(--border)',
          '--info-text': 'var(--foreground)',
          '--border-radius': 'var(--radius)',
          ...style,
        } as CSSProperties
      }
      toastOptions={{
        ...toastOptions,
        style: {
          // Use --toast-shadow instead of --lift because Sonner overwrites
          // --lift to 1 / -1 on [data-sonner-toast] for stack direction.
          boxShadow: 'var(--toast-shadow)',
          ...toastOptions?.style,
        },
      }}
      {...props}
    />
  )
}
