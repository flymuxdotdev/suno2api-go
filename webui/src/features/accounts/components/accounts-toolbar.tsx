import { useEffect, useRef } from 'react'
import { msg } from '@/i18n/msg'
import {
  ArrowUpDown,
  Eye,
  EyeOff,
  LayoutGrid,
  List,
  Search,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import type { AccountAuthType, AccountTier } from '../data/types'

export type AccountSort =
  | 'manual'
  | 'priority'
  | 'credits'
  | 'lastUsed'
  | 'failures'
  | 'name'
  | 'created'

export type AccountView = 'card' | 'table'

export type AccountFilters = {
  q: string
  group: string
  tier: AccountTier | 'all'
  authType: AccountAuthType | 'all'
  sort: AccountSort
}

const SORTS: { value: AccountSort; label: string }[] = [
  { value: 'manual', label: msg('Manual (drag to reorder)') },
  { value: 'priority', label: msg('Priority') },
  { value: 'credits', label: msg('Credits left') },
  { value: 'lastUsed', label: msg('Last used') },
  { value: 'failures', label: msg('Most failures') },
  { value: 'name', label: msg('Name') },
  { value: 'created', label: msg('Newest') },
]

const TIERS: { value: AccountTier | 'all'; label: string }[] = [
  { value: 'all', label: msg('All plans') },
  { value: 'premier', label: 'Premier' },
  { value: 'pro', label: 'Pro' },
  { value: 'free', label: msg('Free') },
]

type AccountsToolbarProps = {
  filters: AccountFilters
  onChange: (patch: Partial<AccountFilters>) => void
  groups: { id: string; name: string }[]
  privacy: boolean
  onPrivacyChange: (on: boolean) => void
  view: AccountView
  onViewChange: (view: AccountView) => void
}

/** Search, filters, sort, privacy and the card/table switch. */
export function AccountsToolbar({
  filters,
  onChange,
  groups,
  privacy,
  onPrivacyChange,
  view,
  onViewChange,
}: AccountsToolbarProps) {
  const { t } = useTranslation()
  const searchRef = useRef<HTMLInputElement>(null)

  // "/" jumps to the search box, as in kiro2api, unless the user is typing.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== '/' || e.metaKey || e.ctrlKey || e.altKey) return
      const target = e.target
      if (
        target instanceof Element &&
        target.closest('input, textarea, select, [contenteditable=true]')
      )
        return
      e.preventDefault()
      searchRef.current?.focus()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])
  return (
    <div className='flex flex-wrap items-center gap-2'>
      <div className='relative w-full sm:w-64'>
        <Search className='pointer-events-none absolute start-2.5 top-1/2 size-4 -translate-y-1/2 text-muted-foreground' />
        <Input
          ref={searchRef}
          value={filters.q}
          onChange={(e) => onChange({ q: e.target.value })}
          onKeyDown={(e) => {
            if (e.key === 'Escape') {
              onChange({ q: '' })
              e.currentTarget.blur()
            }
          }}
          placeholder={t('Search name, note or proxy')}
          aria-label={t('Search accounts')}
          aria-keyshortcuts='/'
          className='h-8 ps-8 pe-8'
        />
        <kbd className='pointer-events-none absolute end-2 top-1/2 -translate-y-1/2 rounded border bg-muted px-1.5 font-mono text-[10px] text-muted-foreground'>
          /
        </kbd>
      </div>
      <Select
        value={filters.group}
        onValueChange={(group) => onChange({ group })}
      >
        <SelectTrigger size='sm' className='h-8 w-32' aria-label={t('Group')}>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value='all'>{t('All groups')}</SelectItem>
          <SelectItem value='none'>{t('Ungrouped')}</SelectItem>
          {groups.map((g) => (
            <SelectItem key={g.id} value={g.id}>
              {g.name}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      <Select
        value={filters.tier}
        onValueChange={(tier) =>
          onChange({ tier: tier as AccountFilters['tier'] })
        }
      >
        <SelectTrigger size='sm' className='h-8 w-28' aria-label={t('Plan')}>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {TIERS.map((tier) => (
            <SelectItem key={tier.value} value={tier.value}>
              {t(tier.label)}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      <Select
        value={filters.authType}
        onValueChange={(authType) =>
          onChange({ authType: authType as AccountFilters['authType'] })
        }
      >
        <SelectTrigger size='sm' className='h-8 w-28' aria-label={t('Type')}>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value='all'>{t('All types')}</SelectItem>
          <SelectItem value='oauth'>OAuth</SelectItem>
          <SelectItem value='mcp'>MCP</SelectItem>
        </SelectContent>
      </Select>
      <Select
        value={filters.sort}
        onValueChange={(sort) => onChange({ sort: sort as AccountSort })}
      >
        <SelectTrigger size='sm' className='h-8 w-48' aria-label={t('Sort by')}>
          <ArrowUpDown className='size-3.5' />
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {SORTS.map((s) => (
            <SelectItem key={s.value} value={s.value}>
              {t(s.label)}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>

      <Button
        variant={privacy ? 'secondary' : 'outline'}
        size='sm'
        className='h-8'
        aria-pressed={privacy}
        onClick={() => onPrivacyChange(!privacy)}
        title={t('Hide account names, notes and proxy addresses on screen')}
      >
        {privacy ? <EyeOff /> : <Eye />}
        {privacy ? t('Privacy: on') : t('Privacy: off')}
      </Button>
      <div
        role='group'
        aria-label={t('View')}
        className='inline-flex h-8 items-center rounded-md border bg-muted/50 p-0.5'
      >
        {(
          [
            ['card', LayoutGrid, msg('Cards')],
            ['table', List, msg('List')],
          ] as const
        ).map(([value, Icon, label]) => (
          <button
            key={value}
            type='button'
            aria-pressed={view === value}
            onClick={() => onViewChange(value)}
            className={cn(
              'inline-flex h-full items-center gap-1.5 rounded px-2.5 text-xs text-muted-foreground transition-colors hover:text-foreground',
              view === value && 'border bg-card text-foreground shadow-xs'
            )}
          >
            <Icon className='size-3.5' />
            {t(label)}
          </button>
        ))}
      </div>
    </div>
  )
}
