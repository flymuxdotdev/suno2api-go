import { useState } from 'react'
import { Check, Copy, KeyRound, TriangleAlert } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import type { IssuedKey } from '../data/types'

type KeyRevealDialogProps = {
  /** The key just created or rotated; null closes the dialog. */
  issued: IssuedKey | null
  onClose: () => void
}

/**
 * Shows a new key once, after create or rotate: the server never returns
 * it again, so it must be copied now.
 */
export function KeyRevealDialog({ issued, onClose }: KeyRevealDialogProps) {
  const { t } = useTranslation()
  const [copied, setCopied] = useState(false)

  const copy = async (key: string) => {
    try {
      await navigator.clipboard.writeText(key)
      setCopied(true)
      toast.success(t('Key copied'))
    } catch {
      toast.error(t('Could not copy; select the key and copy it by hand.'))
    }
  }

  return (
    <Dialog
      open={issued !== null}
      onOpenChange={(open) => {
        if (!open) {
          setCopied(false)
          onClose()
        }
      }}
    >
      <DialogContent className='sm:max-w-lg'>
        <DialogHeader>
          <DialogTitle className='flex items-center gap-2'>
            <KeyRound className='size-5' />
            {issued ? t('Key for {{name}}', { name: issued.name }) : null}
          </DialogTitle>
          <DialogDescription>
            {t('Clients send it as Authorization: Bearer <key>.')}
          </DialogDescription>
        </DialogHeader>
        {issued && (
          <div className='space-y-3'>
            <div className='flex gap-2'>
              <Input
                readOnly
                value={issued.key}
                className='font-mono text-xs'
                aria-label={t('API key')}
                onFocus={(e) => e.target.select()}
              />
              <Button
                type='button'
                variant='outline'
                onClick={() => void copy(issued.key)}
              >
                {copied ? <Check /> : <Copy />}
                {t('Copy')}
              </Button>
            </div>
            <p className='flex items-start gap-2 rounded-lg border border-amber-500/30 bg-amber-500/10 p-3 text-xs text-amber-700 dark:text-amber-300'>
              <TriangleAlert className='mt-0.5 size-4 shrink-0' />
              {t(
                'This is the only time the key is shown. Save it somewhere safe; if it is lost, generate a new one.'
              )}
            </p>
          </div>
        )}
        <DialogFooter>
          <Button
            onClick={() => {
              setCopied(false)
              onClose()
            }}
          >
            {t('I have saved it')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
