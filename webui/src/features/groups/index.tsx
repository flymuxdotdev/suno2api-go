import { useMemo, useState } from 'react'
import {
  FolderTree,
  MoreHorizontal,
  Pencil,
  Plus,
  RefreshCw,
  Trash2,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useFormatDateTime } from '@/lib/format'
import { useCan } from '@/lib/session'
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
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { BulkActionBar } from '@/components/bulk-action-bar'
import { ConfirmDialog } from '@/components/confirm-dialog'
import { AppHeader } from '@/components/layout/app-header'
import { SectionPage } from '@/components/layout/section-page'
import { SearchInput } from '@/components/search-input'
import { useDeleteGroups, useGroupPool } from './api'
import { GroupFormDialog } from './components/group-form-dialog'
import type { GroupWithCounts } from './data/types'

/**
 * Account groups: their own entity that accounts join and
 * API keys bind to, each with a dispatch policy and (for Suno) the models
 * its keys may use. Renames and deletes reach every reference.
 */
export function Groups() {
  const { t } = useTranslation()
  const can = useCan()
  const canCreate = can('group:create')
  const canUpdate = can('group:update')
  const canDelete = can('group:delete')
  const hasRowActions = canUpdate || canDelete
  const { data, isPending, isFetching, refetch } = useGroupPool()
  const remove = useDeleteGroups()
  const formatDateTime = useFormatDateTime()

  const [q, setQ] = useState('')
  const [selected, setSelected] = useState<Set<string>>(new Set())
  const [form, setForm] = useState<'create' | GroupWithCounts | null>(null)
  const [toDelete, setToDelete] = useState<GroupWithCounts[] | null>(null)

  const groups = useMemo(() => data?.groups ?? [], [data])
  const ungroupedWaitingTasks = data?.ungroupedWaitingTasks ?? 0
  const rows = useMemo(() => {
    const needle = q.trim().toLowerCase()
    return needle
      ? groups.filter((g) =>
          [g.name, g.description].some((s) => s.toLowerCase().includes(needle))
        )
      : groups
  }, [groups, q])

  const chosen = groups.filter((g) => selected.has(g.id))
  const allChosen = rows.length > 0 && rows.every((g) => selected.has(g.id))
  const toggle = (id: string, on: boolean) =>
    setSelected((s) => {
      const next = new Set(s)
      if (on) next.add(id)
      else next.delete(id)
      return next
    })

  const dispatchLabel = (g: GroupWithCounts) => {
    const base =
      g.dispatch === 'balanced'
        ? t('Balanced')
        : g.dispatch === 'priority'
          ? t('By priority')
          : t('Global')
    const order =
      g.dispatch !== 'balanced' && g.priorityOrder !== 'inherit'
        ? g.priorityOrder === 'high'
          ? t('lower number first')
          : t('higher number first')
        : null
    return order ? `${base} · ${order}` : base
  }

  const refs = (toDelete ?? []).reduce(
    (n, g) => n + g.accountCount + g.keyCount,
    0
  )

  const colCount = 8 + (canDelete ? 1 : 0) + (hasRowActions ? 1 : 0)

  return (
    <>
      <AppHeader />
      <SectionPage
        title={t('Group Management')}
        actions={
          <>
            <Button
              variant='outline'
              size='sm'
              onClick={() => void refetch()}
              disabled={isFetching}
            >
              <RefreshCw className={cn(isFetching && 'animate-spin')} />
              {t('Refresh')}
            </Button>
            {canCreate && (
              <Button size='sm' onClick={() => setForm('create')}>
                <Plus />
                {t('New group')}
              </Button>
            )}
          </>
        }
      >
        <div
          className={cn('space-y-3', canDelete && chosen.length > 0 && 'pb-16')}
        >
          <div className='flex flex-wrap items-center gap-2'>
            <SearchInput
              value={q}
              onChange={setQ}
              placeholder={t('Search group name or note')}
              aria-label={t('Search groups')}
            />
            {ungroupedWaitingTasks > 0 && (
              <Badge
                variant='outline'
                className='border-amber-500/40 bg-amber-500/15 px-2 py-0.5 text-xs font-medium text-amber-700 tabular-nums dark:text-amber-300'
                title={t(
                  'Unassigned generation tasks from unbound API keys waiting for a free account slot'
                )}
              >
                {t('Ungrouped queue: {{count}}', {
                  count: ungroupedWaitingTasks,
                })}
              </Badge>
            )}
          </div>

          <div className='overflow-hidden rounded-lg border'>
            <Table>
              <TableHeader>
                <TableRow>
                  {canDelete && (
                    <TableHead className='w-10 bg-table-header'>
                      <Checkbox
                        checked={allChosen}
                        onCheckedChange={(on) =>
                          setSelected(
                            on ? new Set(rows.map((g) => g.id)) : new Set()
                          )
                        }
                        aria-label={t('Select all')}
                      />
                    </TableHead>
                  )}
                  <TableHead className='bg-table-header'>
                    {t('Group name')}
                  </TableHead>
                  <TableHead className='bg-table-header'>{t('Note')}</TableHead>
                  <TableHead className='bg-table-header text-end'>
                    {t('Account count')}
                  </TableHead>
                  <TableHead className='bg-table-header text-end'>
                    {t('Bound keys')}
                  </TableHead>
                  <TableHead className='bg-table-header text-end'>
                    {t('Queued')}
                  </TableHead>
                  <TableHead className='bg-table-header'>
                    {t('Dispatch policy')}
                  </TableHead>
                  <TableHead className='bg-table-header'>
                    {t('Models')}
                  </TableHead>
                  <TableHead className='bg-table-header'>
                    {t('Created')}
                  </TableHead>
                  {hasRowActions && (
                    <TableHead className='w-12 bg-table-header'>
                      <span className='sr-only'>{t('Actions')}</span>
                    </TableHead>
                  )}
                </TableRow>
              </TableHeader>
              <TableBody>
                {rows.length === 0 ? (
                  <TableRow>
                    <TableCell
                      colSpan={colCount}
                      className='h-40 text-center text-muted-foreground'
                    >
                      {isPending ? (
                        t('Loading...')
                      ) : groups.length === 0 ? (
                        <span className='inline-flex flex-col items-center gap-2'>
                          <FolderTree className='size-6' />
                          {t('No groups yet.')}
                        </span>
                      ) : (
                        t('No groups match the search.')
                      )}
                    </TableCell>
                  </TableRow>
                ) : (
                  rows.map((g) => (
                    <TableRow
                      key={g.id}
                      data-state={canDelete && selected.has(g.id) && 'selected'}
                    >
                      {canDelete && (
                        <TableCell>
                          <Checkbox
                            checked={selected.has(g.id)}
                            onCheckedChange={(on) => toggle(g.id, on === true)}
                            aria-label={t('Select {{name}}', { name: g.name })}
                          />
                        </TableCell>
                      )}
                      <TableCell className='font-medium'>{g.name}</TableCell>
                      <TableCell className='max-w-64 truncate text-muted-foreground'>
                        {g.description || '—'}
                      </TableCell>
                      <TableCell className='text-end tabular-nums'>
                        {g.accountCount}
                      </TableCell>
                      <TableCell className='text-end tabular-nums'>
                        {g.keyCount}
                      </TableCell>
                      <TableCell className='text-end tabular-nums'>
                        {g.waitingTasks > 0 ? (
                          <Badge
                            variant='outline'
                            className='border-amber-500/40 bg-amber-500/15 px-1.5 py-0 font-mono text-[11px] font-medium text-amber-700 tabular-nums dark:text-amber-300'
                            title={t(
                              'Unassigned generation tasks waiting for a free account slot in this group'
                            )}
                          >
                            {g.waitingTasks}
                          </Badge>
                        ) : (
                          <span className='text-muted-foreground'>0</span>
                        )}
                      </TableCell>
                      <TableCell>
                        <Badge variant='outline' className='font-normal'>
                          {dispatchLabel(g)}
                        </Badge>
                      </TableCell>
                      <TableCell>
                        {g.models.length === 0 ? (
                          <span className='text-xs text-muted-foreground'>
                            {t('All models')}
                          </span>
                        ) : (
                          <div className='flex flex-wrap gap-1'>
                            {g.models.map((m) => (
                              <Badge
                                key={m}
                                variant='secondary'
                                className='px-1.5 py-0 font-mono text-[11px]'
                              >
                                {m}
                              </Badge>
                            ))}
                          </div>
                        )}
                      </TableCell>
                      <TableCell className='text-sm whitespace-nowrap text-muted-foreground'>
                        {formatDateTime(g.createdAt)}
                      </TableCell>
                      {hasRowActions && (
                        <TableCell className='text-end'>
                          <DropdownMenu modal={false}>
                            <DropdownMenuTrigger asChild>
                              <Button
                                size='icon'
                                variant='ghost'
                                className='size-7'
                                aria-label={t('Actions for {{name}}', {
                                  name: g.name,
                                })}
                              >
                                <MoreHorizontal className='size-4' />
                              </Button>
                            </DropdownMenuTrigger>
                            <DropdownMenuContent align='end' className='w-40'>
                              {canUpdate && (
                                <DropdownMenuItem onSelect={() => setForm(g)}>
                                  <Pencil />
                                  {t('Edit')}
                                </DropdownMenuItem>
                              )}
                              {canUpdate && canDelete && (
                                <DropdownMenuSeparator />
                              )}
                              {canDelete && (
                                <DropdownMenuItem
                                  variant='destructive'
                                  onSelect={() => setToDelete([g])}
                                >
                                  <Trash2 />
                                  {t('Delete')}
                                </DropdownMenuItem>
                              )}
                            </DropdownMenuContent>
                          </DropdownMenu>
                        </TableCell>
                      )}
                    </TableRow>
                  ))
                )}
              </TableBody>
            </Table>
          </div>
          {canDelete && (
            <BulkActionBar
              count={chosen.length}
              onClear={() => setSelected(new Set())}
            >
              <Button
                variant='ghost'
                size='sm'
                className='text-destructive hover:text-destructive'
                onClick={() => setToDelete(chosen)}
              >
                <Trash2 />
                {t('Delete')}
              </Button>
            </BulkActionBar>
          )}
        </div>
      </SectionPage>

      <GroupFormDialog
        target={form}
        names={groups.map((g) => g.name)}
        onClose={() => setForm(null)}
      />
      <ConfirmDialog
        open={toDelete !== null}
        onOpenChange={(open) => !open && setToDelete(null)}
        destructive
        title={t('Delete groups?')}
        desc={
          refs > 0
            ? t(
                '{{count}} accounts and API keys use these groups. Deleting takes the accounts out of them and unbinds the keys, which may then use any account. This cannot be undone.',
                { count: refs }
              )
            : t('Nothing uses these groups. This cannot be undone.')
        }
        confirmText={t('Delete')}
        isLoading={remove.isPending}
        handleConfirm={() =>
          toDelete &&
          remove.mutate(
            toDelete.map((g) => g.id),
            {
              onSuccess: () => {
                setToDelete(null)
                setSelected(new Set())
              },
            }
          )
        }
      />
    </>
  )
}
