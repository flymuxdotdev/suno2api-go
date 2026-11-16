import { useState } from 'react'
import { ChevronRight, SearchIcon } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import {
  groupLabel,
  type PermissionGroup,
  permissionLabel,
} from './permission-labels'

type PermissionPickerProps = {
  groups: PermissionGroup[]
  value: string[]
  onChange: (codes: string[]) => void
  /** Show every box checked, as for the super role. */
  allChecked?: boolean
  disabled?: boolean
}

/**
 * The permissions of a role as a two-level tree, matching the codes'
 * `resource:action` shape: a foldable row per group with a select-all box
 * and its count, then one row per permission with its code. A filter narrows
 * both levels by name or code.
 */
export function PermissionPicker({
  groups,
  value,
  onChange,
  allChecked = false,
  disabled = false,
}: PermissionPickerProps) {
  const { t } = useTranslation()
  const [query, setQuery] = useState('')
  const [collapsed, setCollapsed] = useState<ReadonlySet<string>>(new Set())
  const selected = new Set(value)
  const isOn = (code: string) => allChecked || selected.has(code)

  const toggle = (codes: string[], checked: boolean) => {
    const next = new Set(selected)
    for (const code of codes) {
      if (checked) next.add(code)
      else next.delete(code)
    }
    onChange([...next])
  }

  const fold = (group: string) => {
    const next = new Set(collapsed)
    if (!next.delete(group)) next.add(group)
    setCollapsed(next)
  }
  const allFolded = groups.every(({ group }) => collapsed.has(group))

  const needle = query.trim().toLowerCase()
  const filtering = needle !== ''
  const shown = groups
    .map((g) => ({
      ...g,
      rows: filtering
        ? g.permissions.filter(
            (p) =>
              permissionLabel(t, p).toLowerCase().includes(needle) ||
              p.code.toLowerCase().includes(needle)
          )
        : g.permissions,
    }))
    .filter((g) => g.rows.length > 0)

  return (
    <div className='space-y-2'>
      <div className='flex items-center gap-2'>
        <div className='relative flex-1'>
          <SearchIcon
            aria-hidden='true'
            className='absolute inset-s-2.5 top-1/2 size-4 -translate-y-1/2 text-muted-foreground'
          />
          <Input
            type='search'
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            // The picker sits inside the role form; Enter must not submit it.
            onKeyDown={(e) => {
              if (e.key === 'Enter') e.preventDefault()
            }}
            placeholder={t('Filter permissions')}
            aria-label={t('Filter permissions')}
            className='h-8 ps-8'
          />
        </div>
        <Button
          type='button'
          variant='ghost'
          size='sm'
          disabled={filtering}
          onClick={() =>
            setCollapsed(
              allFolded ? new Set() : new Set(groups.map((g) => g.group))
            )
          }
        >
          {allFolded ? t('Expand all') : t('Collapse all')}
        </Button>
      </div>

      {shown.length === 0 ? (
        <p className='rounded-md border px-3 py-6 text-center text-sm text-muted-foreground'>
          {t('No permissions match.')}
        </p>
      ) : (
        <div className='overflow-hidden rounded-md border'>
          {shown.map(({ group, permissions, rows }) => {
            const codes = permissions.map((p) => p.code)
            const count = codes.filter(isOn).length
            const name = groupLabel(t, group)
            // A filter shows every match, folded group or not.
            const open = filtering || !collapsed.has(group)
            const headingId = `permission-group-${group}`
            const listId = `permission-list-${group}`
            return (
              <fieldset
                key={group}
                aria-labelledby={headingId}
                className='border-t first:border-t-0'
              >
                <div className='flex items-center gap-3 bg-muted/40 ps-3 pe-1'>
                  <Checkbox
                    aria-label={t('Select all in {{group}}', { group: name })}
                    disabled={disabled}
                    checked={
                      count === codes.length
                        ? true
                        : count > 0
                          ? 'indeterminate'
                          : false
                    }
                    onCheckedChange={(checked) =>
                      toggle(codes, checked === true)
                    }
                  />
                  <button
                    type='button'
                    aria-expanded={open}
                    aria-controls={listId}
                    disabled={filtering}
                    onClick={() => fold(group)}
                    className='flex min-w-0 flex-1 items-center gap-2 py-2 pe-2 text-start outline-none focus-visible:ring-2 focus-visible:ring-ring/50 disabled:cursor-default'
                  >
                    <span
                      id={headingId}
                      className='truncate text-sm font-medium'
                    >
                      {name}
                    </span>
                    <span className='ms-auto text-xs text-muted-foreground tabular-nums'>
                      {count}/{codes.length}
                    </span>
                    <ChevronRight
                      aria-hidden='true'
                      className={cn(
                        'size-4 shrink-0 text-muted-foreground transition-transform',
                        open && 'rotate-90'
                      )}
                    />
                  </button>
                </div>
                {open && (
                  <ul id={listId} className='border-t'>
                    {rows.map((permission) => {
                      const id = `permission-${permission.code}`
                      return (
                        <li key={permission.code}>
                          <label
                            htmlFor={id}
                            className={cn(
                              'flex items-center gap-3 py-2 ps-10 pe-3 text-sm',
                              !disabled && 'cursor-pointer hover:bg-muted/40'
                            )}
                          >
                            <Checkbox
                              id={id}
                              disabled={disabled}
                              checked={isOn(permission.code)}
                              onCheckedChange={(checked) =>
                                toggle([permission.code], checked === true)
                              }
                            />
                            <span className='min-w-0 flex-1'>
                              {permissionLabel(t, permission)}
                            </span>
                            <code className='shrink-0 font-mono text-xs text-muted-foreground'>
                              {permission.code}
                            </code>
                          </label>
                        </li>
                      )
                    })}
                  </ul>
                )}
              </fieldset>
            )
          })}
        </div>
      )}
    </div>
  )
}
