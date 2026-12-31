import type { ColumnDef } from '@tanstack/react-table'
import type { TFunction } from 'i18next'
import {
  Activity,
  Copy,
  Lock,
  MoreHorizontal,
  Pencil,
  ShieldAlert,
  ShieldCheck,
  ShieldX,
  Trash2,
} from 'lucide-react'
import { TONES } from '@/lib/tones'
import { cn } from '@/lib/utils'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { proxyAddress } from '../data/seeds'
import type { Proxy } from '../data/types'

type ColumnOptions = {
  t: TFunction
  relative: (iso: string) => string
  proxyById: Map<string, Proxy>
  canUpdate: boolean
  canDelete: boolean
  testing: (id: string) => boolean
  onTest: (proxy: Proxy) => void
  onEdit: (proxy: Proxy) => void
  onCopy: (proxy: Proxy) => void
  onDelete: (proxy: Proxy) => void
  onShowAccounts: (proxy: Proxy) => void
}

const DAY = 86_400_000

/** "US" → 🇺🇸 */
function flag(country: string) {
  const code = country.trim().toUpperCase()
  if (!/^[A-Z]{2}$/.test(code)) return ''
  return String.fromCodePoint(
    ...[...code].map((c) => 0x1f1e6 + c.charCodeAt(0) - 65)
  )
}

/** The proxies table, as sub2api's IP list plus the Suno check. */
export function getProxyColumns({
  t,
  relative,
  proxyById,
  canUpdate,
  canDelete,
  testing,
  onTest,
  onEdit,
  onCopy,
  onDelete,
  onShowAccounts,
}: ColumnOptions): ColumnDef<Proxy>[] {
  const selectColumn: ColumnDef<Proxy>[] =
    canUpdate || canDelete
      ? [
          {
            id: 'select',
            header: ({ table }) => (
              <Checkbox
                checked={
                  table.getIsAllPageRowsSelected() ||
                  (table.getIsSomePageRowsSelected() && 'indeterminate')
                }
                onCheckedChange={(v) =>
                  table.toggleAllPageRowsSelected(v === true)
                }
                aria-label={t('Select page')}
              />
            ),
            cell: ({ row }) => (
              <Checkbox
                checked={row.getIsSelected()}
                onCheckedChange={(v) => row.toggleSelected(v === true)}
                aria-label={t('Select {{name}}', { name: row.original.name })}
              />
            ),
            meta: { className: 'w-10' },
          },
        ]
      : []

  return [
    ...selectColumn,
    {
      id: 'name',
      header: t('Name'),
      cell: ({ row: { original: p } }) => (
        <div className='max-w-48 min-w-28'>
          <div className='truncate font-medium'>{p.name}</div>
          {p.note && (
            <div className='truncate text-xs text-muted-foreground'>
              {p.note}
            </div>
          )}
        </div>
      ),
    },
    {
      id: 'address',
      header: t('Address'),
      cell: ({ row: { original: p } }) => {
        const upstream = p.upstreamProxyId
          ? proxyById.get(p.upstreamProxyId)
          : undefined
        const upstreamUnavailable =
          upstream !== undefined && upstream.status !== 'active'
        return (
          <div className='whitespace-nowrap'>
            <div className='flex items-center gap-1.5 font-mono text-xs'>
              <span>{proxyAddress(p)}</span>
              {p.hasAuth && (
                <Lock
                  className='size-3 text-muted-foreground'
                  aria-label={t('With username and password')}
                />
              )}
            </div>
            {upstream && (
              <div
                className={cn(
                  'mt-0.5 text-xs',
                  upstreamUnavailable
                    ? 'text-destructive'
                    : 'text-muted-foreground'
                )}
                title={
                  upstreamUnavailable
                    ? t('Upstream proxy {{name}} is unavailable', {
                        name: upstream.name,
                      })
                    : `${upstream.name} (${proxyAddress(upstream)})`
                }
              >
                {t('via {{name}}', { name: upstream.name })}
              </div>
            )}
          </div>
        )
      },
    },
    {
      id: 'exit',
      header: t('Exit IP'),
      cell: ({ row: { original: p } }) =>
        p.check?.exitIp ? (
          <div className='text-xs whitespace-nowrap'>
            <div className='font-mono'>{p.check.exitIp}</div>
            {p.check.country && (
              <div className='text-muted-foreground'>
                {[flag(p.check.country), p.check.city ?? p.check.country]
                  .filter(Boolean)
                  .join(' ')}
              </div>
            )}
          </div>
        ) : (
          <span className='text-xs text-muted-foreground'>—</span>
        ),
    },
    {
      id: 'status',
      header: t('Status'),
      cell: ({ row: { original: p } }) => {
        const failing = p.status === 'active' && p.check && !p.check.ok
        const [label, cls] =
          p.status === 'expired'
            ? [t('Expired'), TONES.danger]
            : p.status === 'disabled'
              ? [t('Disabled'), TONES.muted]
              : failing
                ? [t('Failing'), TONES.warning]
                : [t('Enabled'), TONES.success]
        return (
          <Badge
            variant='outline'
            className={cls}
            title={failing ? (p.check?.error ?? undefined) : undefined}
          >
            {label}
          </Badge>
        )
      },
    },
    {
      id: 'latency',
      header: t('Latency'),
      cell: ({ row: { original: p } }) => {
        if (!p.check)
          return (
            <span className='text-xs text-muted-foreground'>
              {t('Not checked')}
            </span>
          )
        const ms = p.check.latencyMs
        return (
          <div
            className='text-xs whitespace-nowrap'
            title={t('Checked {{when}}', { when: relative(p.check.checkedAt) })}
          >
            {ms === null ? (
              <span className='text-destructive'>{t('Failed')}</span>
            ) : (
              <span
                className={cn(
                  'font-medium tabular-nums',
                  ms < 200
                    ? 'text-emerald-600 dark:text-emerald-400'
                    : ms < 400
                      ? 'text-amber-600 dark:text-amber-400'
                      : 'text-red-600 dark:text-red-400'
                )}
              >
                {ms} ms
              </span>
            )}
            <div className='text-muted-foreground'>
              {relative(p.check.checkedAt)}
            </div>
          </div>
        )
      },
    },
    {
      id: 'suno',
      header: 'Suno',
      cell: ({ row: { original: p } }) => {
        const suno = p.check?.suno
        if (!suno)
          return <span className='text-xs text-muted-foreground'>—</span>
        const [Icon, label, cls] =
          suno === 'ok'
            ? [
                ShieldCheck,
                t('Reachable'),
                'text-emerald-600 dark:text-emerald-400',
              ]
            : suno === 'captcha'
              ? [
                  ShieldAlert,
                  t('Captcha'),
                  'text-amber-600 dark:text-amber-400',
                ]
              : [ShieldX, t('Blocked'), 'text-red-600 dark:text-red-400']
        return (
          <span
            className={cn('inline-flex items-center gap-1 text-xs', cls)}
            title={
              suno === 'captcha'
                ? t('suno.com asks for a captcha through this IP')
                : undefined
            }
          >
            <Icon className='size-3.5' />
            {label}
          </span>
        )
      },
    },
    {
      id: 'accounts',
      header: t('Account count'),
      cell: ({ row: { original: p } }) => {
        const over = p.maxAccounts !== null && p.accountCount > p.maxAccounts
        return (
          <button
            type='button'
            onClick={() => onShowAccounts(p)}
            className={cn(
              'inline-flex items-center rounded-md px-2 py-0.5 text-xs font-medium whitespace-nowrap tabular-nums transition-colors',
              over
                ? 'bg-red-500/10 text-red-600 hover:bg-red-500/20 dark:text-red-400'
                : p.accountCount > 0
                  ? 'bg-teal-500/10 text-teal-700 hover:bg-teal-500/20 dark:text-teal-300'
                  : 'bg-muted text-muted-foreground hover:bg-muted/70'
            )}
            title={
              over
                ? t('More accounts than this IP should carry (cap {{max}})', {
                    max: p.maxAccounts,
                  })
                : p.maxAccounts === null
                  ? t('No cap; click to see the accounts')
                  : t('Cap {{max}}; click to see the accounts', {
                      max: p.maxAccounts,
                    })
            }
          >
            {t('{{count}} accounts', { count: p.accountCount })}
          </button>
        )
      },
    },
    {
      id: 'expiry',
      header: t('Expires'),
      cell: ({ row: { original: p } }) => {
        if (!p.expiresAt)
          return (
            <span className='text-xs text-muted-foreground'>
              {t('Never expires')}
            </span>
          )
        const left = Date.parse(p.expiresAt) - Date.now()
        const fallback =
          p.fallback === 'backup'
            ? t('then backup')
            : p.fallback === 'direct'
              ? t('then direct')
              : null
        return (
          <div className='text-xs whitespace-nowrap'>
            <span
              className={cn(
                left <= 0
                  ? 'text-destructive'
                  : left < 7 * DAY && 'text-amber-600 dark:text-amber-400'
              )}
            >
              {left <= 0 ? t('Expired') : relative(p.expiresAt)}
            </span>
            {fallback && (
              <div className='text-muted-foreground'>{fallback}</div>
            )}
          </div>
        )
      },
    },
    {
      id: 'actions',
      header: () => <span className='sr-only'>{t('Actions')}</span>,
      cell: ({ row: { original: p } }) => {
        return (
          <div className='flex justify-end'>
            <DropdownMenu modal={false}>
              <DropdownMenuTrigger asChild>
                <Button
                  size='icon'
                  variant='ghost'
                  className='size-7'
                  aria-label={t('Actions for {{name}}', { name: p.name })}
                >
                  {testing(p.id) ? (
                    <Activity className='size-4 animate-pulse' />
                  ) : (
                    <MoreHorizontal className='size-4' />
                  )}
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align='end' className='w-48'>
                {canUpdate && (
                  <DropdownMenuItem
                    disabled={testing(p.id)}
                    onSelect={() => onTest(p)}
                  >
                    <Activity />
                    {t('Test')}
                  </DropdownMenuItem>
                )}
                <DropdownMenuItem onSelect={() => onCopy(p)}>
                  <Copy />
                  {t('Copy proxy URL')}
                </DropdownMenuItem>
                {canUpdate && (
                  <DropdownMenuItem onSelect={() => onEdit(p)}>
                    <Pencil />
                    {t('Edit')}
                  </DropdownMenuItem>
                )}
                {canDelete && (
                  <>
                    <DropdownMenuSeparator />
                    <DropdownMenuItem
                      variant='destructive'
                      onSelect={() => onDelete(p)}
                    >
                      <Trash2 />
                      {t('Delete')}
                    </DropdownMenuItem>
                  </>
                )}
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
        )
      },
      meta: { className: 'w-12' },
    },
  ]
}
