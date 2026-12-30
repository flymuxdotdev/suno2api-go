import { useState } from 'react'
import { Activity, Boxes, Check, Play, RefreshCw } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useCan } from '@/lib/session'
import { cn } from '@/lib/utils'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import {
  useCheckAccountConnectivity,
  useFetchAccountModels,
  useUpdateAccount,
} from '../api'
import type { AccountModel, SunoAccount } from '../data/types'
import {
  type EffectiveAccountModel,
  effectiveAccountModels,
} from '../lib/models'
import { AccountTestDialog } from './account-test-dialog'

type AccountModelsDialogProps = {
  account: SunoAccount
  open: boolean
  onClose: () => void
}

/**
 * Displays the configured models for an account (or the default catalog when
 * unrestricted) with per-model live tests and an explicit "Fetch latest models"
 * action that never silently overwrites saved selections.
 */
export function AccountModelsDialog({
  account,
  open,
  onClose,
}: AccountModelsDialogProps) {
  const { t } = useTranslation()
  const can = useCan()
  const canUpdate = can('account:update')
  const isV0 = account.authType === 'v0'
  const fetchModels = useFetchAccountModels()
  const checkConn = useCheckAccountConnectivity()
  const updateAccount = useUpdateAccount()
  const [testModel, setTestModel] = useState<EffectiveAccountModel | null>(null)
  const [fetched, setFetched] = useState<{
    tier: string
    models: AccountModel[]
  } | null>(null)

  const handleClose = () => {
    setFetched(null)
    onClose()
  }

  const effective = effectiveAccountModels(account.models, account.modelMapping)
  const displayedModels: EffectiveAccountModel[] =
    fetched?.models ?? effective.items
  const isUnrestricted = !fetched && effective.isUnrestricted

  return (
    <>
      <Dialog open={open} onOpenChange={(o) => !o && handleClose()}>
        <DialogContent className='flex max-h-[85vh] flex-col gap-0 p-0 sm:max-w-2xl'>
          <DialogHeader className='px-6 pt-6 pb-4'>
            <div className='flex items-center gap-2 pe-8'>
              <DialogTitle className='flex min-w-0 flex-1 items-center gap-2'>
                <Boxes className='size-5 shrink-0' />
                <span className='truncate'>
                  {t('{{name}} models', { name: account.name })}
                </span>
              </DialogTitle>
              {canUpdate &&
                (isV0 ? (
                  <Button
                    type='button'
                    variant='outline'
                    size='sm'
                    className='h-8 shrink-0 text-xs'
                    disabled={
                      account.status === 'disabled' || checkConn.isPending
                    }
                    onClick={() => checkConn.mutate(account.id)}
                  >
                    <Activity
                      className={cn(
                        'size-3.5',
                        checkConn.isPending && 'animate-pulse'
                      )}
                    />
                    {checkConn.isPending
                      ? t('Testing connectivity…')
                      : t('Test connectivity')}
                  </Button>
                ) : (
                  <Button
                    type='button'
                    variant='outline'
                    size='sm'
                    className='h-8 shrink-0 text-xs'
                    disabled={
                      account.status === 'disabled' || fetchModels.isPending
                    }
                    onClick={() =>
                      fetchModels.mutate(account.id, {
                        onSuccess: (res) => setFetched(res),
                      })
                    }
                  >
                    <RefreshCw
                      className={cn(
                        'size-3.5',
                        fetchModels.isPending && 'animate-spin'
                      )}
                    />
                    {fetchModels.isPending
                      ? t('Fetching models…')
                      : t('Fetch latest models')}
                  </Button>
                ))}
            </div>
            <DialogDescription className='flex flex-wrap items-center gap-x-2 gap-y-1'>
              {fetched ? (
                <>
                  <span className='text-emerald-600 dark:text-emerald-400'>
                    {fetched.tier
                      ? t('Fetched {{count}} models ({{tier}})', {
                          count: fetched.models.length,
                          tier: fetched.tier,
                        })
                      : t('Fetched {{count}} models', {
                          count: fetched.models.length,
                        })}
                  </span>
                  {canUpdate && (
                    <Button
                      type='button'
                      size='sm'
                      variant='secondary'
                      className='h-6 px-2 text-xs'
                      disabled={updateAccount.isPending}
                      onClick={() =>
                        updateAccount.mutate(
                          {
                            id: account.id,
                            patch: {
                              name: account.name,
                              note: account.note,
                              priority: account.priority,
                              weight: account.weight,
                              groupId: account.group?.id ?? null,
                              proxyId: account.proxy?.id ?? null,
                              models: fetched.models,
                              modelMapping: account.modelMapping,
                            },
                          },
                          { onSuccess: () => setFetched(null) }
                        )
                      }
                    >
                      <Check className='size-3.5' />
                      {t('Apply to account')}
                    </Button>
                  )}
                </>
              ) : isUnrestricted ? (
                <span>
                  {t(
                    'Preset models allowed by default (no custom whitelist or mapping configured).'
                  )}
                </span>
              ) : (
                <span>
                  {t('Account {{name}}, {{count}} models', {
                    name: account.name,
                    count: effective.items.length,
                  })}
                </span>
              )}
            </DialogDescription>
          </DialogHeader>

          <div className='min-h-0 flex-1 overflow-y-auto px-6 pb-6'>
            {displayedModels.length === 0 ? (
              <div className='rounded-xl border border-dashed px-4 py-10 text-center text-sm text-muted-foreground'>
                {t('No upstream models returned for this account.')}
              </div>
            ) : (
              <ul className='space-y-3'>
                {displayedModels.map((model) => (
                  <ModelCard
                    key={`${model.name}::${model.mv}`}
                    model={model}
                    onTest={canUpdate ? () => setTestModel(model) : undefined}
                  />
                ))}
              </ul>
            )}
          </div>
        </DialogContent>
      </Dialog>

      {canUpdate && (
        <AccountTestDialog
          account={account}
          model={testModel}
          open={testModel !== null}
          onClose={() => setTestModel(null)}
        />
      )}
    </>
  )
}

function ModelCard({
  model,
  onTest,
}: {
  model: EffectiveAccountModel
  onTest?: () => void
}) {
  const { t } = useTranslation()

  return (
    <li className='rounded-xl border bg-muted/20 p-4'>
      <div className='flex items-start justify-between gap-3'>
        <div className='min-w-0'>
          <div className='flex flex-wrap items-center gap-2'>
            <span className='font-semibold'>{model.label || model.name}</span>
            {model.isDefault && (
              <Badge variant='secondary' className='px-1.5 py-0'>
                {t('Default')}
              </Badge>
            )}
            {model.mappedTo && (
              <Badge
                variant='outline'
                className='border-purple-200 bg-purple-50 px-1.5 py-0 font-mono text-[11px] font-normal text-purple-700 dark:border-purple-800 dark:bg-purple-950/30 dark:text-purple-300'
              >
                → {model.mappedTo}
              </Badge>
            )}
          </div>
          <div className='font-mono text-xs text-muted-foreground'>
            {model.name}
            {model.mv && model.mv !== model.name && (
              <span className='opacity-60'> · {model.mv}</span>
            )}
          </div>
        </div>
        {onTest && (
          <Button
            type='button'
            variant='outline'
            size='sm'
            className='shrink-0'
            onClick={onTest}
          >
            <Play />
            {t('Real test')}
          </Button>
        )}
      </div>
      {model.description && (
        <p className='mt-2 text-sm text-muted-foreground'>
          {model.description}
        </p>
      )}
    </li>
  )
}
