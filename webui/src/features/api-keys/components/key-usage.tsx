import { cn } from '@/lib/utils'

/** Used against the limit; red past 80%. */
export function Usage({
  used,
  limit,
  unit,
  number,
}: {
  used: number
  limit: number | null
  unit: string
  number: (n: number) => string
}) {
  const ratio = limit ? Math.min(1, used / limit) : 0
  return (
    <div className='ms-auto w-36 space-y-1'>
      <div className='text-end text-xs whitespace-nowrap tabular-nums'>
        <span className='font-medium'>{number(used)}</span>
        <span className='text-muted-foreground'>
          {' / '}
          {limit === null ? '∞' : number(limit)} {unit}
        </span>
      </div>
      {limit !== null && (
        <div className='h-1 overflow-hidden rounded-full bg-muted'>
          <div
            className={cn(
              'h-full rounded-full',
              limit === 0 || ratio > 0.8
                ? 'bg-red-500'
                : ratio > 0.6
                  ? 'bg-amber-500'
                  : 'bg-emerald-500'
            )}
            style={{ width: `${limit === 0 ? 100 : ratio * 100}%` }}
          />
        </div>
      )}
    </div>
  )
}
