/**
 * Badge colours shared by every list, so a status reads the same on each
 * page: enabled/healthy is green, disabled is grey, error/expired is red,
 * anything needing attention is amber.
 */
export const TONES = {
  success:
    'border-emerald-500/30 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400',
  muted: 'border-slate-400/30 bg-slate-400/10 text-muted-foreground',
  warning:
    'border-amber-500/30 bg-amber-500/10 text-amber-600 dark:text-amber-400',
  danger: 'border-red-500/30 bg-red-500/10 text-red-600 dark:text-red-400',
} as const
