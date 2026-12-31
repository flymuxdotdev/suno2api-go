import { useSortable } from '@dnd-kit/sortable'
import { CSS } from '@dnd-kit/utilities'
import { GripVertical, Pencil, Play, RotateCcw } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useNumbers, useRelativeTime } from '@/lib/format'
import { useCan } from '@/lib/session'
import { cn } from '@/lib/utils'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { useAceAccountAction } from '../api'
import {
  ACE_STATE_STYLES,
  type AceAccount,
  type AceAccountAction,
  aceAccountState,
  maskAceName,
} from '../types'
import {
  AceAccountMenu,
  AceAccountSwitch,
  AceSuggestedAction,
} from './ace-account-actions'
import {
  AceAuthBadge,
  AceStateBadge,
  AceTierBadge,
} from './ace-account-bits'
import { AceCreditsBlock } from './ace-account-credits'

type AceAccountCardProps = {
  account: AceAccount
  now: number
  selected: boolean
  onSelectedChange: (v: boolean) => void
  privacy: boolean
  draggable: boolean
  onEdit: () => void
  onReimport: () => void
  onTest: () => void
}

export function AceAccountCard({
  account,
  now,
  selected,
  onSelectedChange,
  privacy,
  draggable,
  onEdit,
  onReimport,
  onTest,
}: AceAccountCardProps) {
  const { t } = useTranslation()
  const can = useCan()
  const canUpdate = can('account:update')
  const canDelete = can('account:delete')
  const canSelect = canUpdate || canDelete
  const run = useAceAccountAction()
  const relative = useRelativeTime()
  const fmt = useNumbers()

  const state = aceAccountState(account, now)
  const name = privacy ? maskAceName(account.name) : account.name
  const reason = account.statusMessage ?? account.cooldownReason
  const mappingEntries = Object.entries(account.modelMapping ?? {})

  const {
    attributes,
    listeners,
    setNodeRef,
    setActivatorNodeRef,
    transform,
    transition,
    isDragging,
  } = useSortable({ id: account.id, disabled: !draggable })

  const go = (action: AceAccountAction) =>
    run.mutate({ action, ids: [account.id] })

  return (
    <div
      ref={setNodeRef}
      style={{ transform: CSS.Translate.toString(transform), transition }}
      className={cn(
        'flex h-full min-w-0 flex-col rounded-2xl border bg-card transition-[border-color,box-shadow]',
        isDragging
          ? 'relative z-10 opacity-80 shadow-md'
          : 'hover:border-primary/30 hover:shadow-md',
        ACE_STATE_STYLES[state].card,
        selected && 'border-primary/60 ring-1 ring-primary/30'
      )}
    >
      {/* Header */}
      <div className='space-y-1.5 px-4 pt-3 pb-2'>
        <div className='flex min-w-0 items-start justify-between gap-3'>
          <div className='flex min-w-0 flex-1 items-start gap-2'>
            {canSelect && (
              <label
                className='-ms-1 flex size-6 shrink-0 cursor-pointer items-center justify-center rounded-full transition-colors hover:bg-accent'
                title={selected ? t('Deselect account') : t('Select account')}
              >
                <Checkbox
                  className='size-3.5 rounded-full border-primary/50 [&_svg]:size-2.5'
                  checked={selected}
                  onCheckedChange={(v) => onSelectedChange(v === true)}
                  aria-label={t('Select {{name}}', { name })}
                />
              </label>
            )}
            <div className='min-w-0 flex-1'>
              <div
                className='truncate text-sm leading-6 font-semibold'
                title={name}
              >
                {name}
              </div>
              {account.note && !privacy && (
                <div className='truncate text-xs text-muted-foreground'>
                  {account.note}
                </div>
              )}
            </div>
          </div>
          <span className='mt-0.5 shrink-0'>
            <AceAccountSwitch account={account} />
          </span>
        </div>

        <div className='flex min-w-0 flex-wrap items-center gap-1'>
          <AceTierBadge tier={account.tier} />
          <AceAuthBadge />
          {account.group && (
            <Badge
              variant='secondary'
              className='max-w-32 px-1.5 py-0'
              title={
                privacy
                  ? t('Group hidden')
                  : t('Group: {{name}}', { name: account.group.name })
              }
            >
              <span className='truncate'>
                {privacy ? t('Group hidden') : account.group.name}
              </span>
            </Badge>
          )}
          <span
            className='ms-auto text-[10px] text-muted-foreground tabular-nums'
            title={new Date(account.createdAt).toLocaleString()}
          >
            {t('Added {{when}}', { when: relative(account.createdAt) })}
          </span>
        </div>

        {state !== 'available' && (
          <div className='flex min-w-0 flex-wrap items-center gap-1.5'>
            <AceStateBadge account={account} now={now} />
            {reason && (
              <span className='min-w-0 truncate text-xs text-muted-foreground'>
                {reason}
              </span>
            )}
          </div>
        )}
      </div>

      {/* Body */}
      <div className='flex flex-1 flex-col gap-2 px-4 pb-3'>
        <div className='flex items-start justify-between gap-2 py-1'>
          <Stat label={t('Priority')} value={String(account.priority)} />
          <Stat label={t('Weight')} value={`×${account.weight}`} />
          <Stat
            label={t('Failures')}
            value={fmt.number(account.failureCount)}
            danger={account.failureCount > 0}
          />
          <Stat
            label={t('Refresh failures')}
            value={fmt.number(account.refreshFailureCount)}
            danger={account.refreshFailureCount > 0}
          />
          <div className='flex min-w-0 flex-col items-end gap-1'>
            <span
              className='max-w-full truncate text-[11px] text-muted-foreground'
              title={t('Successes')}
            >
              {t('Successes')}
            </span>
            {canUpdate ? (
              <button
                type='button'
                onClick={() => go('resetSuccess')}
                disabled={run.isPending}
                className='inline-flex min-h-5 max-w-full items-center gap-1 rounded text-xs font-medium tabular-nums transition-colors hover:text-primary'
                title={t('{{count}} successes · click to reset', {
                  count: account.successCount,
                })}
              >
                <span className='truncate'>
                  {fmt.number(account.successCount)}
                </span>
                <RotateCcw className='size-3 shrink-0 text-muted-foreground' />
              </button>
            ) : (
              <span className='inline-flex min-h-5 items-center text-xs font-medium tabular-nums'>
                {fmt.number(account.successCount)}
              </span>
            )}
          </div>
        </div>

        <div className='flex flex-col gap-1 text-[11px]'>
          <div className='flex min-w-0 items-center justify-between gap-3'>
            <span className='shrink-0 text-muted-foreground'>
              {t('Last used')}
            </span>
            <span className='truncate text-end text-foreground/80 tabular-nums'>
              {account.lastUsedAt ? relative(account.lastUsedAt) : '—'}
            </span>
          </div>
          <div className='flex min-w-0 items-center justify-between gap-3'>
            <span className='shrink-0 text-muted-foreground'>{t('Proxy')}</span>
            <span
              className='truncate text-end font-mono text-foreground/80'
              title={
                account.proxy && !privacy ? account.proxy.display : undefined
              }
            >
              {account.proxy
                ? privacy
                  ? t('Address hidden')
                  : account.proxy.display
                : t('Direct')}
            </span>
          </div>
        </div>

        {account.models.length > 0 && (
          <div className='flex flex-wrap gap-1 pt-0.5'>
            {account.models.map((m) => (
              <Badge
                key={m.id}
                variant='outline'
                className='px-1.5 py-0 text-[10px]'
              >
                {m.name}
              </Badge>
            ))}
          </div>
        )}

        {mappingEntries.length > 0 && (
          <div className='flex flex-wrap gap-1'>
            {mappingEntries.map(([from, to]) => (
              <Badge
                key={from}
                variant='secondary'
                className='px-1.5 py-0 font-mono text-[10px]'
              >
                {from} → {to}
              </Badge>
            ))}
          </div>
        )}

        <div className='mt-auto flex flex-col gap-2 border-t border-border/40 pt-2.5'>
          <AceCreditsBlock account={account} />
        </div>
      </div>

      {/* Footer */}
      <div className='mx-4 flex min-h-11 flex-wrap items-center gap-1 border-t border-border/40 py-1.5'>
        {draggable && (
          <Button
            ref={setActivatorNodeRef}
            size='icon'
            variant='ghost'
            style={{ WebkitUserSelect: 'none' }}
            className='size-8 shrink-0 cursor-grab touch-none select-none active:cursor-grabbing'
            title={t('Drag to reorder')}
            aria-label={t('Reorder {{name}}', { name })}
            {...attributes}
            {...listeners}
          >
            <GripVertical />
          </Button>
        )}
        <span className='min-w-0 flex-1' />
        <AceSuggestedAction account={account} now={now} />
        {canUpdate && (
          <Button
            size='icon'
            variant='outline'
            className='size-8 shrink-0 rounded-full'
            onClick={onTest}
            title={t('Test ACE generation')}
            aria-label={t('Test ACE generation')}
          >
            <Play />
          </Button>
        )}
        {canUpdate && (
          <Button
            size='icon'
            variant='outline'
            className='size-8 shrink-0 rounded-full'
            onClick={onEdit}
            disabled={privacy}
            title={privacy ? t('Turn privacy off to edit') : t('Edit')}
            aria-label={t('Edit account')}
          >
            <Pencil />
          </Button>
        )}
        <AceAccountMenu
          account={account}
          onReimport={onReimport}
          onTest={onTest}
        />
      </div>
    </div>
  )
}

function Stat({
  label,
  value,
  danger,
}: {
  label: string
  value: string
  danger?: boolean
}) {
  return (
    <div className='flex min-w-0 flex-col items-start gap-1'>
      <span
        className='max-w-full truncate text-[11px] text-muted-foreground'
        title={label}
      >
        {label}
      </span>
      <span
        className={cn(
          'inline-flex min-h-5 max-w-full items-center truncate text-xs font-medium tabular-nums',
          danger && 'text-destructive'
        )}
      >
        {value}
      </span>
    </div>
  )
}
