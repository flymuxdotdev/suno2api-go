import { KeyRound, Music, Plug } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { useProxyAccounts } from '../api'
import { proxyAddress } from '../data/seeds'
import type { Proxy } from '../data/types'

type ProxyAccountsDialogProps = {
  /** The proxy whose accounts to list; null closes the dialog. */
  proxy: Proxy | null
  onClose: () => void
}

/**
 * The accounts that reach Suno through one proxy, as sub2api's: name,
 * type and note, opened from the account count.
 */
export function ProxyAccountsDialog({
  proxy,
  onClose,
}: ProxyAccountsDialogProps) {
  const { t } = useTranslation()
  const accounts = useProxyAccounts(proxy?.id ?? null)
  const list = accounts.data ?? []

  return (
    <Dialog open={proxy !== null} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className='flex max-h-[80vh] flex-col gap-0 p-0 sm:max-w-xl'>
        <DialogHeader className='border-b px-6 pt-6 pb-4'>
          <DialogTitle>{t('Accounts using this IP')}</DialogTitle>
          <DialogDescription className='font-mono text-xs'>
            {proxy ? proxyAddress(proxy) : null}
          </DialogDescription>
        </DialogHeader>
        <div className='min-h-0 flex-1 overflow-y-auto px-6 py-4'>
          {accounts.isPending ? (
            <p className='py-6 text-center text-sm text-muted-foreground'>
              {t('Loading...')}
            </p>
          ) : list.length === 0 ? (
            <p className='py-6 text-center text-sm text-muted-foreground'>
              {t('No account uses this proxy.')}
            </p>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead className='bg-table-header'>
                    {t('Account name')}
                  </TableHead>
                  <TableHead className='bg-table-header'>{t('Type')}</TableHead>
                  <TableHead className='bg-table-header'>{t('Note')}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {list.map((a) => (
                  <TableRow key={a.id}>
                    <TableCell className='font-medium'>
                      {a.name}
                      {a.status !== 'active' && (
                        <span className='ms-2 text-xs text-muted-foreground'>
                          {a.status === 'disabled' ? t('Disabled') : t('Error')}
                        </span>
                      )}
                    </TableCell>
                    <TableCell>
                      <span className='inline-flex items-center gap-2 rounded-md bg-violet-500/10 px-2 py-0.5 text-xs text-violet-700 dark:text-violet-300'>
                        <span className='inline-flex items-center gap-1'>
                          <Music className='size-3.5' />
                          Suno
                        </span>
                        <span className='inline-flex items-center gap-1'>
                          {a.authType === 'mcp' ? (
                            <Plug className='size-3.5' />
                          ) : (
                            <KeyRound className='size-3.5' />
                          )}
                          {a.authType === 'mcp' ? 'MCP' : 'OAuth'}
                        </span>
                      </span>
                    </TableCell>
                    <TableCell className='max-w-48 truncate text-muted-foreground'>
                      {a.note || '-'}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </div>
        <DialogFooter className='border-t px-6 py-4'>
          <Button variant='outline' onClick={onClose}>
            {t('Close')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
