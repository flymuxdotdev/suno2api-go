import { useState } from 'react'
import { DotsHorizontalIcon } from '@radix-ui/react-icons'
import type { RoleOut } from '@/client/types.gen'
import { Eye, Pencil, Trash2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useCan } from '@/lib/session'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuShortcut,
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
import { Pagination } from '@/components/data-table'
import { PageFooter } from '@/components/layout/section-page'

const DEFAULT_PAGE_SIZE = 20

export type RoleAction = 'edit' | 'view' | 'delete'

type RolesTableProps = {
  roles: RoleOut[] | undefined
  isLoading: boolean
  onAction: (action: RoleAction, role: RoleOut) => void
}

export function RolesTable({ roles, isLoading, onAction }: RolesTableProps) {
  const { t } = useTranslation()
  const can = useCan()
  const canUpdate = can('role:update')
  const canDelete = can('role:delete')
  // Roles are few and fetched whole (the role pickers need them all), so
  // they are paged here rather than by the API.
  const [pageIndex, setPageIndex] = useState(0)
  const [pageSize, setPageSize] = useState(DEFAULT_PAGE_SIZE)
  const total = roles?.length ?? 0
  // Stay on a real page when roles are deleted from the last one.
  const page = Math.min(pageIndex, Math.max(0, Math.ceil(total / pageSize) - 1))
  const shown = roles?.slice(page * pageSize, (page + 1) * pageSize)

  return (
    <div className='min-h-40 flex-1 overflow-hidden rounded-lg border'>
      <Table containerClassName='h-full overflow-auto'>
        <TableHeader className='sticky top-0 z-10'>
          <TableRow>
            <TableHead>{t('Role name')}</TableHead>
            <TableHead>{t('Code')}</TableHead>
            <TableHead>{t('Permissions')}</TableHead>
            <TableHead className='text-end'>{t('Users')}</TableHead>
            <TableHead className='w-12'>
              <span className='sr-only'>{t('Actions')}</span>
            </TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {isLoading ? (
            <TableRow>
              <TableCell colSpan={5} className='h-24 text-center'>
                {t('Loading...')}
              </TableCell>
            </TableRow>
          ) : shown?.length ? (
            shown.map((role) => {
              // The super role is immutable; built-in roles stay forever.
              const editable = canUpdate && !role.isSuper
              const deletable = canDelete && !role.isBuiltin
              return (
                <TableRow key={role.id}>
                  <TableCell className='max-w-80'>
                    <div className='flex flex-wrap items-center gap-2'>
                      <span className='font-medium'>{role.name}</span>
                      {role.isBuiltin && (
                        <Badge variant='secondary'>{t('Built-in')}</Badge>
                      )}
                      {role.isSuper && <Badge>{t('Super')}</Badge>}
                    </div>
                    {role.description && (
                      <p className='truncate text-xs text-muted-foreground'>
                        {role.description}
                      </p>
                    )}
                  </TableCell>
                  <TableCell className='font-mono text-sm'>
                    {role.code}
                  </TableCell>
                  <TableCell>
                    {role.isSuper
                      ? t('All permissions')
                      : t('{{count}} permissions', {
                          count: role.permissions.length,
                        })}
                  </TableCell>
                  <TableCell className='text-end tabular-nums'>
                    {role.userCount}
                  </TableCell>
                  <TableCell>
                    <DropdownMenu modal={false}>
                      <DropdownMenuTrigger asChild>
                        <Button
                          variant='ghost'
                          className='flex h-8 w-8 p-0 data-[state=open]:bg-muted'
                        >
                          <DotsHorizontalIcon className='h-4 w-4' />
                          <span className='sr-only'>
                            {t('Actions for {{name}}', { name: role.name })}
                          </span>
                        </Button>
                      </DropdownMenuTrigger>
                      <DropdownMenuContent align='end' className='w-40'>
                        {editable ? (
                          <DropdownMenuItem
                            onClick={() => onAction('edit', role)}
                          >
                            {t('Edit')}
                            <DropdownMenuShortcut>
                              <Pencil size={16} />
                            </DropdownMenuShortcut>
                          </DropdownMenuItem>
                        ) : (
                          <DropdownMenuItem
                            onClick={() => onAction('view', role)}
                          >
                            {t('View details')}
                            <DropdownMenuShortcut>
                              <Eye size={16} />
                            </DropdownMenuShortcut>
                          </DropdownMenuItem>
                        )}
                        {deletable && (
                          <>
                            <DropdownMenuSeparator />
                            <DropdownMenuItem
                              variant='destructive'
                              onClick={() => onAction('delete', role)}
                            >
                              {t('Delete')}
                              <DropdownMenuShortcut>
                                <Trash2 size={16} />
                              </DropdownMenuShortcut>
                            </DropdownMenuItem>
                          </>
                        )}
                      </DropdownMenuContent>
                    </DropdownMenu>
                  </TableCell>
                </TableRow>
              )
            })
          ) : (
            <TableRow>
              <TableCell colSpan={5} className='h-24 text-center'>
                {t('No results.')}
              </TableCell>
            </TableRow>
          )}
        </TableBody>
      </Table>
      <PageFooter>
        <Pagination
          pageIndex={page}
          pageSize={pageSize}
          rowCount={total}
          onPageChange={setPageIndex}
          onPageSizeChange={(size) => {
            setPageSize(size)
            setPageIndex(0)
          }}
        />
      </PageFooter>
    </div>
  )
}
