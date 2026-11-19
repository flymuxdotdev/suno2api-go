import { useTranslation } from 'react-i18next'
import { Badge } from '@/components/ui/badge'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import type { SunoAccount } from '../data/types'

type AccountModelsDialogProps = {
  account: SunoAccount
  open: boolean
  onClose: () => void
}

/** The Suno models this account's plan lets it use. */
export function AccountModelsDialog({
  account,
  open,
  onClose,
}: AccountModelsDialogProps) {
  const { t } = useTranslation()
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className='sm:max-w-md'>
        <DialogHeader>
          <DialogTitle>{t('Available models')}</DialogTitle>
          <DialogDescription>
            {t('What {{name}} can generate with, from its Suno plan.', {
              name: account.name,
            })}
          </DialogDescription>
        </DialogHeader>
        {account.models.length === 0 ? (
          <p className='py-6 text-center text-sm text-muted-foreground'>
            {t('Not known yet: the billing info has not been read.')}
          </p>
        ) : (
          <ul className='divide-y rounded-lg border'>
            {account.models.map((m) => (
              <li
                key={m.mv}
                className='flex items-center justify-between gap-3 px-3 py-2'
              >
                <div className='min-w-0'>
                  <div className='font-mono text-sm'>{m.name}</div>
                  <div className='font-mono text-xs text-muted-foreground'>
                    {m.mv}
                  </div>
                </div>
                {m.isDefault && (
                  <Badge variant='secondary'>{t('Default')}</Badge>
                )}
              </li>
            ))}
          </ul>
        )}
      </DialogContent>
    </Dialog>
  )
}
