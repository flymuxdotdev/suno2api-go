import { useState } from 'react'
import { PROXY_SPONSORS, PROXY_SPONSOR_INQUIRY } from '@/config/sponsors'
import { ExternalLink } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'
import { Badge } from '@/components/ui/badge'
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
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Textarea } from '@/components/ui/textarea'
import { LabeledField } from '@/components/labeled-field'
import { PasswordInput } from '@/components/password-input'
import { useAddProxies, useUpdateProxy } from '../api'
import { proxyAddress } from '../data/seeds'
import type {
  Proxy,
  ProxyFallback,
  ProxyInput,
  ProxyProtocol,
} from '../data/types'
import { expiryFromDateInput, expiryToDateInput } from '../lib/expiry'
import { parseProxyLines } from '../lib/parse'

const NONE = '__none__'

type ProxyFormDialogProps = {
  /** 'create' to add, or the proxy to edit; null closes the dialog. */
  target: 'create' | Proxy | null
  /** Every proxy, for the backup choice and quick-add duplicates. */
  proxies: Proxy[]
  onClose: () => void
}

/**
 * Adds or edits proxies, as sub2api's: one by one ("Standard") or many at
 * once ("Quick add", one URL per line), plus how many accounts may share
 * the IP, when it expires and what happens then.
 */
export function ProxyFormDialog({
  target,
  proxies,
  onClose,
}: ProxyFormDialogProps) {
  const { t } = useTranslation()
  const editing = target !== null && target !== 'create' ? target : null
  const [mode, setMode] = useState<'standard' | 'quick'>('standard')

  return (
    <Dialog
      open={target !== null}
      onOpenChange={(o) => {
        if (!o) {
          setMode('standard')
          onClose()
        }
      }}
    >
      <DialogContent className='flex max-h-[90vh] flex-col gap-0 p-0 sm:max-w-lg'>
        <DialogHeader className='px-6 pt-6 pb-4'>
          <DialogTitle>
            {editing
              ? t('Edit proxy {{name}}', { name: editing.name })
              : t('Add proxy')}
          </DialogTitle>
          <DialogDescription>
            {t(
              'Accounts reach Suno through these proxies. Keep few accounts per IP: Suno flags shared IPs.'
            )}
          </DialogDescription>
        </DialogHeader>
        {!editing && target !== null && (
          <div className='px-6 pb-4'>
            <div
              role='tablist'
              className='inline-flex rounded-md border bg-muted/50 p-0.5 text-xs'
            >
              {(
                [
                  ['standard', t('Standard')],
                  ['quick', t('Quick add')],
                ] as const
              ).map(([value, label]) => (
                <button
                  key={value}
                  type='button'
                  role='tab'
                  aria-selected={mode === value}
                  onClick={() => setMode(value)}
                  className={cn(
                    'rounded px-3 py-1 text-muted-foreground hover:text-foreground',
                    mode === value && 'border bg-card text-foreground shadow-xs'
                  )}
                >
                  {label}
                </button>
              ))}
            </div>
          </div>
        )}
        {target !== null &&
          (!editing && mode === 'quick' ? (
            <QuickAddForm proxies={proxies} onDone={onClose} />
          ) : (
            <StandardForm
              key={editing?.id ?? 'create'}
              editing={editing}
              proxies={proxies}
              onDone={onClose}
            />
          ))}
      </DialogContent>
    </Dialog>
  )
}

function StandardForm({
  editing,
  proxies,
  onDone,
}: {
  editing: Proxy | null
  proxies: Proxy[]
  onDone: () => void
}) {
  const { t } = useTranslation()
  const add = useAddProxies()
  const update = useUpdateProxy()
  const [name, setName] = useState(editing?.name ?? '')
  const [protocol, setProtocol] = useState<ProxyProtocol>(
    editing?.protocol ?? 'socks5'
  )
  const [host, setHost] = useState(editing?.host ?? '')
  const [port, setPort] = useState(editing ? String(editing.port) : '')
  const [username, setUsername] = useState(editing?.username ?? '')
  const [password, setPassword] = useState('')
  const [maxAccounts, setMaxAccounts] = useState(
    editing ? (editing.maxAccounts?.toString() ?? '') : '3'
  )
  const [expiresAt, setExpiresAt] = useState(
    expiryToDateInput(editing?.expiresAt)
  )
  const [fallback, setFallback] = useState<ProxyFallback>(
    editing?.fallback ?? 'none'
  )
  const [backupId, setBackupId] = useState(editing?.backupProxyId ?? NONE)
  const [upstreamId, setUpstreamId] = useState(editing?.upstreamProxyId ?? NONE)
  const [note, setNote] = useState(editing?.note ?? '')

  const portNum = Number(port)
  const maxNum = maxAccounts.trim() === '' ? null : Number(maxAccounts)
  const valid =
    name.trim() !== '' &&
    host.trim() !== '' &&
    Number.isInteger(portNum) &&
    portNum > 0 &&
    portNum < 65536 &&
    (maxNum === null || (Number.isInteger(maxNum) && maxNum > 0)) &&
    (fallback !== 'backup' || backupId !== NONE)
  const backups = proxies.filter(
    (p) => p.id !== editing?.id && p.status === 'active'
  )
  const usedAsUpstream =
    editing !== null && proxies.some((p) => p.upstreamProxyId === editing.id)
  const upstreams = proxies.filter(
    (p) =>
      p.id !== editing?.id &&
      p.upstreamProxyId === null &&
      (p.status === 'active' || p.id === editing?.upstreamProxyId)
  )

  const input = (): ProxyInput => ({
    name: name.trim(),
    protocol,
    host: host.trim(),
    port: portNum,
    username: username.trim(),
    password,
    maxAccounts: maxNum,
    expiresAt: expiryFromDateInput(expiresAt),
    fallback,
    backupProxyId: fallback === 'backup' ? backupId : null,
    upstreamProxyId: upstreamId === NONE ? null : upstreamId,
    note: note.trim(),
  })

  return (
    <form
      className='flex min-h-0 flex-1 flex-col'
      onSubmit={(e) => {
        e.preventDefault()
        if (!valid) return
        if (editing)
          update.mutate(
            { id: editing.id, input: input() },
            { onSuccess: onDone }
          )
        else add.mutate([input()], { onSuccess: onDone })
      }}
    >
      <div className='min-h-0 flex-1 space-y-5 overflow-y-auto px-6 pb-4'>
        <LabeledField id='proxy-name' label={t('Name')} required>
          <Input
            id='proxy-name'
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder={t('e.g. US West 01')}
          />
        </LabeledField>
        <div className='grid grid-cols-[8rem_1fr_6rem] gap-3'>
          <LabeledField label={t('Protocol')} required>
            <Select
              value={protocol}
              onValueChange={(v) => setProtocol(v as ProxyProtocol)}
            >
              <SelectTrigger className='w-full' aria-label={t('Protocol')}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value='http'>HTTP</SelectItem>
                <SelectItem value='https'>HTTPS</SelectItem>
                <SelectItem value='socks5'>SOCKS5</SelectItem>
                <SelectItem value='socks5h'>
                  {t('SOCKS5H (remote DNS)')}
                </SelectItem>
              </SelectContent>
            </Select>
          </LabeledField>
          <LabeledField id='proxy-host' label={t('Host')} required>
            <Input
              id='proxy-host'
              className='font-mono text-xs'
              value={host}
              onChange={(e) => setHost(e.target.value)}
              placeholder='203.0.113.21'
            />
          </LabeledField>
          <LabeledField id='proxy-port' label={t('Port')} required>
            <Input
              id='proxy-port'
              type='number'
              min={1}
              max={65535}
              value={port}
              onChange={(e) => setPort(e.target.value)}
              placeholder='1080'
            />
          </LabeledField>
        </div>
        <div className='grid gap-3 sm:grid-cols-2'>
          <LabeledField id='proxy-user' label={t('Username')}>
            <Input
              id='proxy-user'
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              autoComplete='off'
            />
          </LabeledField>
          <LabeledField id='proxy-pass' label={t('Password')}>
            <PasswordInput
              id='proxy-pass'
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              autoComplete='new-password'
              placeholder={
                editing?.hasAuth ? t('Leave empty to keep') : undefined
              }
            />
          </LabeledField>
        </div>
        <LabeledField
          label={t('Upstream proxy')}
          hint={
            usedAsUpstream
              ? t(
                  'Other proxies already dial through this proxy; nested proxies support at most 2 hops.'
                )
              : t(
                  'Optional. Dial through this upstream proxy before connecting here (max 2 hops).'
                )
          }
        >
          <Select
            value={upstreamId}
            onValueChange={setUpstreamId}
            disabled={usedAsUpstream}
          >
            <SelectTrigger className='w-full' aria-label={t('Upstream proxy')}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value={NONE}>{t('None (direct)')}</SelectItem>
              {upstreams.map((p) => (
                <SelectItem key={p.id} value={p.id}>
                  <span>{p.name}</span>
                  <span className='ml-1.5 font-mono text-xs text-muted-foreground'>
                    ({proxyAddress(p)})
                  </span>
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </LabeledField>
        <LabeledField
          id='proxy-max'
          label={t('Accounts per IP')}
          hint={t(
            'How many accounts may use this proxy; empty for no cap. Suno flags IPs shared by many accounts.'
          )}
        >
          <Input
            id='proxy-max'
            type='number'
            min={1}
            value={maxAccounts}
            onChange={(e) => setMaxAccounts(e.target.value)}
          />
        </LabeledField>
        <div className='grid gap-3 sm:grid-cols-2'>
          <LabeledField
            id='proxy-expires'
            label={t('Expires on')}
            hint={t('Empty: never.')}
          >
            <Input
              id='proxy-expires'
              type='date'
              value={expiresAt}
              onChange={(e) => setExpiresAt(e.target.value)}
            />
          </LabeledField>
          <LabeledField label={t('When it expires')}>
            <Select
              value={fallback}
              onValueChange={(v) => setFallback(v as ProxyFallback)}
            >
              <SelectTrigger
                className='w-full'
                aria-label={t('When it expires')}
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value='none'>{t('Do nothing')}</SelectItem>
                <SelectItem value='backup'>
                  {t('Move accounts to a backup')}
                </SelectItem>
                <SelectItem value='direct'>{t('Switch to direct')}</SelectItem>
              </SelectContent>
            </Select>
          </LabeledField>
        </div>
        {fallback === 'backup' && (
          <LabeledField label={t('Backup proxy')} required>
            <Select value={backupId} onValueChange={setBackupId}>
              <SelectTrigger
                className='w-full font-mono text-xs'
                aria-label={t('Backup proxy')}
              >
                <SelectValue placeholder={t('Choose a proxy')} />
              </SelectTrigger>
              <SelectContent>
                {backups.map((p) => (
                  <SelectItem key={p.id} value={p.id}>
                    {proxyAddress(p)}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </LabeledField>
        )}
        <LabeledField id='proxy-note' label={t('Note')}>
          <Input
            id='proxy-note'
            value={note}
            onChange={(e) => setNote(e.target.value)}
          />
        </LabeledField>
        {!editing && <ProxySponsorHint />}
      </div>
      <DialogFooter className='border-t px-6 py-4'>
        <Button type='button' variant='outline' onClick={onDone}>
          {t('Cancel')}
        </Button>
        <Button
          type='submit'
          disabled={!valid || add.isPending || update.isPending}
        >
          {editing ? t('Save') : t('Add')}
        </Button>
      </DialogFooter>
    </form>
  )
}

function QuickAddForm({
  proxies,
  onDone,
}: {
  proxies: Proxy[]
  onDone: () => void
}) {
  const { t } = useTranslation()
  const add = useAddProxies()
  const [text, setText] = useState('')
  const [upstreamId, setUpstreamId] = useState(NONE)
  const upstreams = proxies.filter(
    (p) => p.upstreamProxyId === null && p.status === 'active'
  )
  const parsed = parseProxyLines(
    text,
    proxies,
    upstreamId === NONE ? null : upstreamId
  )

  return (
    <form
      className='flex min-h-0 flex-1 flex-col'
      onSubmit={(e) => {
        e.preventDefault()
        if (parsed.proxies.length === 0) return
        add.mutate(parsed.proxies, { onSuccess: onDone })
      }}
    >
      <div className='min-h-0 flex-1 space-y-4 overflow-y-auto px-6 pb-4'>
        <LabeledField
          label={t('Upstream proxy')}
          hint={t(
            'Optional. Apply the same upstream proxy to every proxy in this batch.'
          )}
        >
          <Select value={upstreamId} onValueChange={setUpstreamId}>
            <SelectTrigger className='w-full' aria-label={t('Upstream proxy')}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value={NONE}>{t('None (direct)')}</SelectItem>
              {upstreams.map((p) => (
                <SelectItem key={p.id} value={p.id}>
                  <span>{p.name}</span>
                  <span className='ml-1.5 font-mono text-xs text-muted-foreground'>
                    ({proxyAddress(p)})
                  </span>
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </LabeledField>
        <div className='space-y-2'>
          <LabeledField
            id='proxy-lines'
            label={t('Proxy list')}
            hint={t(
              'One per line: protocol://[user:password@]host:port, with http, https, socks5 or socks5h. Each is named after its host.'
            )}
          >
            <Textarea
              id='proxy-lines'
              rows={8}
              className='font-mono text-xs'
              placeholder={
                'socks5://user:pass@203.0.113.21:1080\nhttp://198.51.100.10:3128'
              }
              value={text}
              onChange={(e) => setText(e.target.value)}
              spellCheck={false}
            />
          </LabeledField>
          <ProxySponsorHint />
          {text.trim() && (
            <p className='flex flex-wrap gap-x-3 text-xs'>
              <span className='text-emerald-600 dark:text-emerald-400'>
                {t('{{count}} valid', { count: parsed.proxies.length })}
              </span>
              {parsed.invalid > 0 && (
                <span className='text-destructive'>
                  {t('{{count}} invalid', { count: parsed.invalid })}
                </span>
              )}
              {parsed.duplicates > 0 && (
                <span className='text-muted-foreground'>
                  {t('{{count}} duplicates', { count: parsed.duplicates })}
                </span>
              )}
            </p>
          )}
        </div>
      </div>
      <DialogFooter className='border-t px-6 py-4'>
        <Button type='button' variant='outline' onClick={onDone}>
          {t('Cancel')}
        </Button>
        <Button
          type='submit'
          disabled={parsed.proxies.length === 0 || add.isPending}
        >
          {t('Add {{count}} proxies', { count: parsed.proxies.length })}
        </Button>
      </DialogFooter>
    </form>
  )
}

function ProxySponsorHint() {
  const { t } = useTranslation()
  if (PROXY_SPONSORS.length > 0) {
    return (
      <div className='flex flex-wrap items-center gap-x-2 gap-y-1 rounded-lg border border-border/60 bg-muted/30 px-2.5 py-1.5 text-xs text-muted-foreground'>
        <Badge
          variant='outline'
          className='h-4 px-1.5 py-0 text-[10px] font-medium text-muted-foreground'
        >
          {t('Sponsored')}
        </Badge>
        {PROXY_SPONSORS.map((sponsor, idx) => (
          <span key={sponsor.id} className='inline-flex items-center gap-1'>
            {idx > 0 && <span aria-hidden='true'>·</span>}
            <a
              href={sponsor.url}
              target='_blank'
              rel='noopener noreferrer sponsored'
              className='inline-flex items-center gap-0.5 font-medium text-foreground/85 hover:text-primary hover:underline'
            >
              {sponsor.name}
              <ExternalLink className='size-3 shrink-0' aria-hidden='true' />
            </a>
            <span className='text-muted-foreground'>{t(sponsor.tagline)}</span>
          </span>
        ))}
      </div>
    )
  }

  return (
    <div className='flex flex-wrap items-center justify-end text-xs text-muted-foreground'>
      <a
        href={PROXY_SPONSOR_INQUIRY.url}
        target='_blank'
        rel='noopener noreferrer'
        className='inline-flex items-center gap-1 hover:text-primary hover:underline'
      >
        {t(PROXY_SPONSOR_INQUIRY.label)}
        <span aria-hidden='true'>→</span>
      </a>
    </div>
  )
}
