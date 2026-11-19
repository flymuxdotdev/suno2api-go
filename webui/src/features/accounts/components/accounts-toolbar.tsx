import { msg } from '@/i18n/msg'
import { Eye, EyeOff, LayoutGrid, Rows3, Search } from 'lucide-react'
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
  return (
    <div className='flex flex-wrap items-center gap-2'>
      <div className='relative w-full sm:w-60'>
        <Search className='pointer-events-none absolute start-2.5 top-1/2 size-4 -translate-y-1/2 text-muted-foreground' />
        <Input
          value={filters.q}
          onChange={(e) => onChange({ q: e.target.value })}
          placeholder={t('Search name, note or proxy')}
          aria-label={t('Search accounts')}
          className='h-8 ps-8'
        />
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
        <SelectTrigger size='sm' className='h-8 w-40' aria-label={t('Sort by')}>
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

      <span className='flex-1' />

      <Button
        variant={privacy ? 'secondary' : 'outline'}
        size='sm'
        className='h-8'
        aria-pressed={privacy}
        onClick={() => onPrivacyChange(!privacy)}
        title={t('Hide account names, notes and proxy addresses on screen')}
      >
        {privacy ? <EyeOff /> : <Eye />}
        {t('Privacy')}
      </Button>
      <div
        role='group'
        aria-label={t('View')}
        className='inline-flex h-8 items-center rounded-md border bg-muted/50 p-0.5'
      >
        {(
          [
            ['card', LayoutGrid, msg('Cards')],
            ['table', Rows3, msg('Table')],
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
