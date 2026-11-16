import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { listRolesOptions } from '@/client/@tanstack/react-query.gen'
import type { RoleOut } from '@/client/types.gen'
import { Plus } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useCan } from '@/lib/session'
import { Button } from '@/components/ui/button'
import { AppHeader } from '@/components/layout/app-header'
import { SectionPage } from '@/components/layout/section-page'
import { RoleDeleteDialog } from './role-delete-dialog'
import { RoleSheet, type RoleSheetMode } from './role-sheet'
import { type RoleAction, RolesTable } from './roles-table'

type DialogState =
  | { kind: 'form'; mode: RoleSheetMode; role?: RoleOut }
  | { kind: 'delete'; role: RoleOut }
  | null

export function Roles() {
  const { t } = useTranslation()
  const can = useCan()
  const roles = useQuery(listRolesOptions())
  const [dialog, setDialog] = useState<DialogState>(null)

  const onAction = (action: RoleAction, role: RoleOut) =>
    setDialog(
      action === 'delete'
        ? { kind: 'delete', role }
        : { kind: 'form', mode: action, role }
    )
  const close = (open: boolean) => {
    if (!open) setDialog(null)
  }

  return (
    <>
      <AppHeader fixed />

      <SectionPage
        fixed
        title={t('Roles')}
        actions={
          can('role:create') && (
            <Button
              size='sm'
              onClick={() => setDialog({ kind: 'form', mode: 'create' })}
            >
              <Plus />
              {t('Create role')}
            </Button>
          )
        }
      >
        <RolesTable
          roles={roles.data}
          isLoading={roles.isPending}
          onAction={onAction}
        />
      </SectionPage>

      {dialog?.kind === 'form' && (
        <RoleSheet
          key={dialog.role?.id ?? 'create'}
          open
          onOpenChange={close}
          mode={dialog.mode}
          role={dialog.role}
        />
      )}
      {dialog?.kind === 'delete' && (
        <RoleDeleteDialog open onOpenChange={close} role={dialog.role} />
      )}
    </>
  )
}
