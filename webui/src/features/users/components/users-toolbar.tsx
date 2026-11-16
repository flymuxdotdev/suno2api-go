import { useEffect, useRef, useState } from 'react'
import { Cross2Icon } from '@radix-ui/react-icons'
import { useTranslation } from 'react-i18next'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { useAssignableRoles } from '../api'
import { statuses, type UserStatus } from '../data/data'

/** The users list filters, i.e. the query of GET /api/admin/users. */
export type UsersFilters = {
  q?: string
  status?: UserStatus
  roleId?: string
}

type UsersToolbarProps = {
  filters: UsersFilters
  /** Called with the changed filters; the caller also resets the page. */
  onChange: (patch: UsersFilters) => void
}

const ALL = '__all__'
const SEARCH_DEBOUNCE_MS = 300

export function UsersToolbar({ filters, onChange }: UsersToolbarProps) {
  const { t } = useTranslation()
  const { canReadRoles, roles } = useAssignableRoles()
  const [query, setQuery] = useState(filters.q ?? '')
  // The last value this input wrote to the URL.
  const committed = useRef(filters.q)

  // Follow external changes (reset, back/forward), but not the echo of our
  // own commit, which could clobber what the user typed meanwhile.
  useEffect(() => {
    if (filters.q !== committed.current) {
      committed.current = filters.q
      setQuery(filters.q ?? '')
    }
  }, [filters.q])

  useEffect(() => {
    const value = query.trim() || undefined
    if (value === committed.current) return
    const timer = setTimeout(() => {
      committed.current = value
      onChange({ q: value })
    }, SEARCH_DEBOUNCE_MS)
    return () => clearTimeout(timer)
  }, [query, onChange])

  const isFiltered = !!(filters.q || filters.status || filters.roleId)

  return (
    <div className='flex flex-wrap items-center gap-2'>
      <Input
        placeholder={t('Search by email or name...')}
        aria-label={t('Search users')}
        value={query}
        onChange={(event) => setQuery(event.target.value)}
        className='h-8 w-full sm:w-62.5'
      />
      <Select
        value={filters.status ?? ALL}
        onValueChange={(value) =>
          onChange({
            status: value === ALL ? undefined : (value as UserStatus),
          })
        }
      >
        <SelectTrigger
          size='sm'
          className='h-8 w-36'
          aria-label={t('Filter by status')}
        >
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value={ALL}>{t('All statuses')}</SelectItem>
          {statuses.map((status) => (
            <SelectItem key={status.value} value={status.value}>
              {t(status.label)}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      {canReadRoles && (
        <Select
          value={filters.roleId ?? ALL}
          onValueChange={(value) =>
            onChange({ roleId: value === ALL ? undefined : value })
          }
        >
          <SelectTrigger
            size='sm'
            className='h-8 w-40'
            aria-label={t('Filter by role')}
          >
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value={ALL}>{t('All roles')}</SelectItem>
            {roles.map((role) => (
              <SelectItem key={role.id} value={role.id}>
                {role.name}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      )}
      {isFiltered && (
        <Button
          variant='ghost'
          onClick={() => {
            committed.current = undefined
            setQuery('')
            onChange({ q: undefined, status: undefined, roleId: undefined })
          }}
          className='h-8 px-2 lg:px-3'
        >
          {t('Reset')}
          <Cross2Icon className='ms-2 h-4 w-4' />
        </Button>
      )}
    </div>
  )
}
