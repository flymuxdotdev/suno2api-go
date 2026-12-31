import { msg } from '@/i18n/msg'
import { ArrowUpDown, Eye, EyeOff, LayoutGrid, List, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { SearchInput } from '@/components/search-input'
import type { AceAccountTier } from '../types'

export type AceAccountSort =
  | 'manual'
  | 'priority'
  | 'credits'
  | 'lastUsed'
  | 'failures'
  | 'name'
  | 'created'

export type AceAccountView = 'card' | 'table'

export type AceAccountFilters = {
  q: string
  group: string
  tier: AceAccountTier | 'all'
  sort: AceAccountSort
}

const SORTS: { value: AceAccountSort; label: string }[] = [
  { value: 'manual', label: msg('Manual (drag to reorder)') },
  { value: 'priority', label: msg('Priority') },
  { value: 'credits', label: msg('Credits left') },
  { value: 'lastUsed', label: msg('Last used') },
  { value: 'failures', label: msg('Most failures') },
  { value: 'name', label: msg('Name') },
  { value: 'created', label: msg('Newest') },
]

const TIERS: { value: AceAccountTier | 'all'; label: string }[] = [
  { value: 'all', label: msg('All plans') },
  { value: 'artist', label: 'Artist' },
  { value: 'creator', label: 'Creator' },
  { value: 'paid', label: msg('Other paid plans') },
  { value: 'free', label: msg('Free') },
]

type AceAccountsToolbarProps = {
  filters: AceAccountFilters
  onChange: (patch: Partial<AceAccountFilters>) => void
  groups: { id: string; name: string }[]
  privacy: boolean
  onPrivacyChange: (on: boolean) => void
  view: AceAccountView
  onViewChange: (view: AceAccountView) => void
  filtered: boolean
  onReset: () => void
}

export function AceAccountsToolbar({
  filters,
  onChange,
  groups,
  privacy,
  onPrivacyChange,
  view,
  onViewChange,
  filtered,
  onReset,
}: AceAccountsToolbarProps) {
  const { t } = useTranslation()
  return (
    <div className='flex flex-wrap items-center gap-2'>
      <SearchInput
        value={filters.q}
        onChange={(q) => onChange({ q })}
        placeholder={t('Search name, note or proxy')}
        aria-label={t('Search accounts')}
      />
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
          onChange({ tier: tier as AceAccountFilters['tier'] })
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
        value={filters.sort}
        onValueChange={(sort) => onChange({ sort: sort as AceAccountSort })}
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

      {filtered && (
        <Button variant='ghost' size='sm' className='h-8' onClick={onReset}>
          {t('Reset')}
          <X />
        </Button>
      )}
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
