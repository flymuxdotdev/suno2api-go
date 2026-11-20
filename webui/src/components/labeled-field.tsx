import type { ReactNode } from 'react'
import { Label } from '@/components/ui/label'

type LabeledFieldProps = {
  /** The input's id, so the label focuses it. */
  id?: string
  label: string
  required?: boolean
  hint?: ReactNode
  children: ReactNode
}

/** A form row: bold label (red asterisk when required), input, hint. */
export function LabeledField({
  id,
  label,
  required,
  hint,
  children,
}: LabeledFieldProps) {
  return (
    <div className='space-y-2'>
      <Label htmlFor={id} className='text-sm font-semibold'>
        {label}
        {required && <span className='text-destructive'>*</span>}
      </Label>
      {children}
      {hint && <p className='text-xs text-muted-foreground'>{hint}</p>}
    </div>
  )
}
