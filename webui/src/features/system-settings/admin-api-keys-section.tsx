import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  createAdminApiKeyMutation,
  deleteAdminApiKeyMutation,
  listAdminApiKeysOptions,
  listAdminApiKeysQueryKey,
} from '@/client/@tanstack/react-query.gen'
import type { AdminApiKey } from '@/client/types.gen'
import { Check, Copy, KeyRound, Loader2, Plus, Trash2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { apiErrorMessage } from '@/lib/api-error'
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
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { ConfirmDialog } from '@/components/confirm-dialog'
import { TitledCard } from '@/components/titled-card'

function formatDate(iso?: string | null) {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  return d.toLocaleDateString()
}

export function AdminApiKeysSection() {
  const { t } = useTranslation()
  const qc = useQueryClient()

  // A key is judged against the moment the list was fetched, not the moment
  // it is drawn.
  const { data, isLoading, dataUpdatedAt } = useQuery(listAdminApiKeysOptions())
  const keys = data?.keys ?? []

  const [createOpen, setCreateOpen] = useState(false)
  const [name, setName] = useState('')
  const [expiresDays, setExpiresDays] = useState('0')

  const [revealed, setRevealed] = useState<{
    name: string
    plaintext: string
  } | null>(null)
  const [copiedField, setCopiedField] = useState<'url' | 'key' | null>(null)

  const [revokeTarget, setRevokeTarget] = useState<AdminApiKey | null>(null)

  const createMut = useMutation({
    ...createAdminApiKeyMutation(),
    onSuccess: (res) => {
      void qc.invalidateQueries({ queryKey: listAdminApiKeysQueryKey() })
      setCreateOpen(false)
      setName('')
      setExpiresDays('0')
      setRevealed({
        name: res.apiKey.name,
        plaintext: res.plainKey,
      })
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })

  const deleteMut = useMutation({
    ...deleteAdminApiKeyMutation(),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: listAdminApiKeysQueryKey() })
      setRevokeTarget(null)
      toast.success(t('Admin API key revoked.'))
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })

  function handleCreate(e: React.FormEvent) {
    e.preventDefault()
    const trimmed = name.trim()
    if (!trimmed) return
    const days = Number(expiresDays)
    createMut.mutate({
      body: {
        name: trimmed,
        expiresInDays: days > 0 ? days : 0,
      },
    })
  }

  async function copyText(text: string, field: 'url' | 'key') {
    try {
      await navigator.clipboard.writeText(text)
      setCopiedField(field)
      setTimeout(
        () => setCopiedField((cur) => (cur === field ? null : cur)),
        2000
      )
    } catch {
      toast.error(t('Could not copy to clipboard'))
    }
  }

  const serverUrl = typeof window !== 'undefined' ? window.location.origin : ''

  return (
    <>
      <TitledCard
        icon={<KeyRound />}
        title={t('Admin API keys')}
        description={t(
          'Personal keys for scripts and the browser extension to access this admin console. Keys inherit your current permissions.'
        )}
        action={
          <Button size='sm' onClick={() => setCreateOpen(true)}>
            <Plus />
            {t('New admin key')}
          </Button>
        }
      >
        {isLoading ? (
          <div className='flex items-center gap-2 py-6 text-sm text-muted-foreground'>
            <Loader2 className='size-4 animate-spin' />
            {t('Loading...')}
          </div>
        ) : keys.length === 0 ? (
          <div className='rounded-lg border border-dashed py-8 text-center'>
            <KeyRound className='mx-auto mb-2 size-6 text-muted-foreground/60' />
            <p className='text-sm text-muted-foreground'>
              {t(
                'No admin API keys yet. Create one to connect the browser extension or automate admin tasks.'
              )}
            </p>
          </div>
        ) : (
          <div className='divide-y rounded-lg border'>
            {keys.map((k) => {
              const expired =
                k.expiresAt && new Date(k.expiresAt).getTime() < dataUpdatedAt
              return (
                <div
                  key={k.id}
                  className='flex flex-wrap items-center justify-between gap-3 px-4 py-3'
                >
                  <div className='min-w-0 space-y-1'>
                    <div className='flex flex-wrap items-center gap-2'>
                      <span className='font-medium'>{k.name}</span>
                      <code className='rounded bg-muted px-1.5 py-0.5 font-mono text-xs text-muted-foreground'>
                        {k.maskedKey}
                      </code>
                      {expired && (
                        <span className='rounded bg-destructive/10 px-1.5 py-0.5 text-xs font-medium text-destructive'>
                          {t('Expired')}
                        </span>
                      )}
                    </div>
                    <p className='text-xs text-muted-foreground'>
                      {t('Created {{date}}', { date: formatDate(k.createdAt) })}
                      {' · '}
                      {k.lastUsedAt
                        ? t('Last used {{date}}', {
                            date: formatDate(k.lastUsedAt),
                          })
                        : t('Never used')}
                      {k.expiresAt && (
                        <>
                          {' · '}
                          {t('Expires {{date}}', {
                            date: formatDate(k.expiresAt),
                          })}
                        </>
                      )}
                    </p>
                  </div>
                  <Button
                    variant='ghost'
                    size='icon'
                    className='text-muted-foreground hover:text-destructive'
                    onClick={() => setRevokeTarget(k)}
                    aria-label={t('Revoke')}
                    title={t('Revoke')}
                  >
                    <Trash2 className='size-4' />
                  </Button>
                </div>
              )
            })}
          </div>
        )}
      </TitledCard>

      <Dialog open={createOpen} onOpenChange={setCreateOpen}>
        <DialogContent className='sm:max-w-md'>
          <form onSubmit={handleCreate}>
            <DialogHeader>
              <DialogTitle>{t('New admin key')}</DialogTitle>
              <DialogDescription>
                {t(
                  'Give this key a memorable label so you know where it is used.'
                )}
              </DialogDescription>
            </DialogHeader>
            <div className='space-y-4 py-4'>
              <div className='space-y-1.5'>
                <Label htmlFor='admin-key-name'>{t('Name')}</Label>
                <Input
                  id='admin-key-name'
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  placeholder={t('e.g. Chrome Extension')}
                  maxLength={100}
                  autoFocus
                  required
                />
              </div>
              <div className='space-y-1.5'>
                <Label htmlFor='admin-key-expires'>{t('Expiration')}</Label>
                <Select value={expiresDays} onValueChange={setExpiresDays}>
                  <SelectTrigger id='admin-key-expires'>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value='0'>{t('Never expires')}</SelectItem>
                    <SelectItem value='30'>{t('30 days')}</SelectItem>
                    <SelectItem value='90'>{t('90 days')}</SelectItem>
                    <SelectItem value='365'>{t('1 year')}</SelectItem>
                  </SelectContent>
                </Select>
              </div>
            </div>
            <DialogFooter>
              <Button
                type='button'
                variant='outline'
                onClick={() => setCreateOpen(false)}
              >
                {t('Cancel')}
              </Button>
              <Button
                type='submit'
                disabled={!name.trim() || createMut.isPending}
              >
                {createMut.isPending && (
                  <Loader2 className='size-4 animate-spin' />
                )}
                {t('Create')}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      <Dialog
        open={revealed !== null}
        onOpenChange={(open) => {
          if (!open) {
            setRevealed(null)
            setCopiedField(null)
          }
        }}
      >
        <DialogContent className='sm:max-w-lg'>
          <DialogHeader>
            <DialogTitle>{t('Admin API key created')}</DialogTitle>
            <DialogDescription>
              {t(
                'Copy this key now. For security, it will not be shown again.'
              )}
            </DialogDescription>
          </DialogHeader>
          {revealed && (
            <div className='space-y-3 py-2'>
              <div className='space-y-1.5'>
                <Label className='text-xs text-muted-foreground'>
                  {t('Server URL')}
                </Label>
                <div className='flex items-center gap-2'>
                  <Input
                    readOnly
                    value={serverUrl}
                    className='font-mono text-xs'
                  />
                  <Button
                    type='button'
                    variant='outline'
                    size='icon'
                    onClick={() => void copyText(serverUrl, 'url')}
                    aria-label={t('Copy')}
                  >
                    {copiedField === 'url' ? (
                      <Check className='size-4 text-emerald-500' />
                    ) : (
                      <Copy className='size-4' />
                    )}
                  </Button>
                </div>
              </div>

              <div className='space-y-1.5'>
                <Label className='text-xs text-muted-foreground'>
                  {t('Admin API key')}
                </Label>
                <div className='flex items-center gap-2'>
                  <Input
                    readOnly
                    value={revealed.plaintext}
                    className='font-mono text-xs'
                  />
                  <Button
                    type='button'
                    variant='outline'
                    size='icon'
                    onClick={() => void copyText(revealed.plaintext, 'key')}
                    aria-label={t('Copy')}
                  >
                    {copiedField === 'key' ? (
                      <Check className='size-4 text-emerald-500' />
                    ) : (
                      <Copy className='size-4' />
                    )}
                  </Button>
                </div>
              </div>

              <p className='text-xs text-muted-foreground'>
                {t(
                  'Paste these into the Suno Cookie Exporter extension or send Authorization: Bearer <key>.'
                )}
              </p>
            </div>
          )}
          <DialogFooter>
            <Button
              type='button'
              onClick={() => {
                setRevealed(null)
                setCopiedField(null)
              }}
            >
              {t('Done')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <ConfirmDialog
        open={revokeTarget !== null}
        onOpenChange={(open) => !open && setRevokeTarget(null)}
        destructive
        title={t('Revoke admin API key?')}
        desc={t(
          '{{name}} will stop working immediately. Any extension or script using it will fail to authenticate.',
          { name: revokeTarget?.name }
        )}
        confirmText={t('Revoke')}
        isLoading={deleteMut.isPending}
        handleConfirm={() => {
          if (revokeTarget) {
            deleteMut.mutate({ path: { id: revokeTarget.id } })
          }
        }}
      />
    </>
  )
}
