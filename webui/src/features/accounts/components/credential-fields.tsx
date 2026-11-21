import type { ReactNode } from 'react'
import { Copy, Link2, RotateCcw } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { useStartMcpAuth } from '../api'
import type { AccountAuthType } from '../data/types'
import {
  type CredentialDraft,
  parseAuthCallback,
  parseCredentialExport,
  parseMcpTokenFile,
} from '../lib/credentials'

/** A labelled form row: bold label, red asterisk when required, hint below. */
export function Field({
  id,
  label,
  required,
  hint,
  children,
}: {
  id?: string
  label: string
  required?: boolean
  hint?: string
  children: ReactNode
}) {
  return (
    <div className='space-y-2'>
      <Label htmlFor={id} className='text-sm font-semibold'>
        {label}
        {required && <span className='text-destructive'>*</span>}
      </Label>
      {children}
      {hint && <p className='text-xs text-muted-foreground'>{hint}</p>}
    </div>
  )
}

type CredentialFieldsProps = {
  type: AccountAuthType
  value: CredentialDraft
  onChange: (value: CredentialDraft) => void
  /** Prefix for the inputs' ids, unique per form. */
  idPrefix: string
  /**
   * MCP: offer both ways (authorize on Suno, import tokens) with a switch.
   * Off, only the draft's own mcpMode shows.
   */
  mcpModeSwitch?: boolean
}

/**
 * The credential inputs for one account type. OAuth: the suno.com web
 * session (refresh token and session id). MCP: the official grant, by
 * authorizing on Suno or by pasting the client id and refresh token.
 */
export function CredentialFields({
  type,
  value,
  onChange,
  idPrefix,
  mcpModeSwitch = true,
}: CredentialFieldsProps) {
  const { t } = useTranslation()
  const set = (patch: Partial<CredentialDraft>) =>
    onChange({ ...value, ...patch })

  if (type === 'oauth') {
    return (
      <>
        <Field
          id={`${idPrefix}-session`}
          label={t('Session ID')}
          hint={t('Optional — automatically discovered when omitted.')}
        >
          <Input
            id={`${idPrefix}-session`}
            className='font-mono text-xs'
            placeholder='sess_…'
            value={value.sessionId}
            onChange={(e) => set({ sessionId: e.target.value })}
            autoComplete='off'
            spellCheck={false}
          />
        </Field>
        <Field
          id={`${idPrefix}-token`}
          label='Refresh Token'
          required
          hint={t(
            'The __client cookie from suno.com. Pasting the exporter JSON also fills in the session ID.'
          )}
        >
          <Textarea
            id={`${idPrefix}-token`}
            rows={3}
            className='font-mono text-xs break-all'
            placeholder={t('Enter the refresh token')}
            value={value.refreshToken}
            onChange={(e) => {
              const parsed = parseCredentialExport(e.target.value)
              if (parsed)
                set({
                  refreshToken: parsed.refreshToken,
                  ...(parsed.sessionId && { sessionId: parsed.sessionId }),
                })
              else set({ refreshToken: e.target.value })
            }}
            autoComplete='off'
            spellCheck={false}
          />
        </Field>
      </>
    )
  }

  return (
    <>
      {mcpModeSwitch && (
        <div
          role='tablist'
          aria-label={t('How to connect MCP')}
          className='inline-flex rounded-md border bg-muted/50 p-0.5 text-xs'
        >
          {(
            [
              ['authorize', t('Authorize on Suno')],
              ['manual', t('Import tokens')],
            ] as const
          ).map(([mode, label]) => (
            <button
              key={mode}
              type='button'
              role='tab'
              aria-selected={value.mcpMode === mode}
              onClick={() => set({ mcpMode: mode })}
              className={cn(
                'rounded px-3 py-1 text-muted-foreground transition-colors hover:text-foreground',
                value.mcpMode === mode &&
                  'border bg-card text-foreground shadow-xs'
              )}
            >
              {label}
            </button>
          ))}
        </div>
      )}

      {value.mcpMode === 'authorize' ? (
        <McpAuthorizeSteps
          value={value}
          onChange={onChange}
          idPrefix={idPrefix}
        />
      ) : (
        <>
          <Field
            id={`${idPrefix}-client`}
            label='Client ID'
            required
            hint={t('The OAuth client the grant was issued to.')}
          >
            <Input
              id={`${idPrefix}-client`}
              className='font-mono text-xs'
              value={value.clientId}
              onChange={(e) => set({ clientId: e.target.value })}
              autoComplete='off'
              spellCheck={false}
            />
          </Field>
          <Field
            id={`${idPrefix}-mcp-token`}
            label='Refresh Token'
            required
            hint={t(
              'From the MCP OAuth flow. Pasting the saved token JSON also fills in the client ID.'
            )}
          >
            <Textarea
              id={`${idPrefix}-mcp-token`}
              rows={3}
              className='font-mono text-xs break-all'
              placeholder={t('Enter the refresh token')}
              value={value.refreshToken}
              onChange={(e) => {
                const parsed = parseMcpTokenFile(e.target.value)
                if (parsed)
                  set({
                    refreshToken: parsed.refreshToken,
                    clientId: parsed.clientId,
                  })
                else set({ refreshToken: e.target.value })
              }}
              autoComplete='off'
              spellCheck={false}
            />
          </Field>
        </>
      )}
    </>
  )
}

function Step({
  n,
  title,
  children,
}: {
  n: number
  title: string
  children: ReactNode
}) {
  return (
    <li className='flex gap-3'>
      <span className='flex size-5 shrink-0 items-center justify-center rounded-full bg-primary/10 text-xs font-semibold text-primary'>
        {n}
      </span>
      <div className='min-w-0 flex-1 space-y-2'>
        <div className='text-sm font-semibold'>{title}</div>
        {children}
      </div>
    </li>
  )
}

/**
 * The MCP authorization, as sub2api does OpenAI's: get the link and copy
 * it, approve it in the browser signed in to that Suno account, then paste
 * back the localhost URL the browser lands on (or just its code). The link
 * is copied rather than opened here, so it can go to whichever browser
 * holds that account's session.
 */
export function McpAuthorizeSteps({
  value,
  onChange,
  idPrefix,
}: Omit<CredentialFieldsProps, 'type' | 'mcpModeSwitch'>) {
  const { t } = useTranslation()
  const start = useStartMcpAuth()
  const flow = value.flow
  const parsed = flow ? parseAuthCallback(value.callback, flow.state) : null
  const problem = parsed && 'error' in parsed ? parsed.error : null

  const copy = async (url: string) => {
    try {
      await navigator.clipboard.writeText(url)
      toast.success(t('Authorization link copied'))
    } catch {
      toast.error(t('Could not copy; select the link and copy it by hand.'))
    }
  }

  return (
    <ol className='space-y-4 rounded-lg border p-3'>
      <Step n={1} title={t('Get the authorization link')}>
        {flow ? (
          <div className='flex gap-2'>
            <Input
              readOnly
              value={flow.authUrl}
              className='font-mono text-xs'
              aria-label={t('Authorization link')}
              onFocus={(e) => e.target.select()}
            />
            <Button
              type='button'
              variant='outline'
              onClick={() => void copy(flow.authUrl)}
            >
              <Copy />
              {t('Copy')}
            </Button>
          </div>
        ) : null}
        <div className='flex flex-wrap gap-2'>
          <Button
            type='button'
            variant={flow ? 'ghost' : 'default'}
            size='sm'
            disabled={start.isPending}
            onClick={() =>
              start.mutate(undefined, {
                onSuccess: (next) => {
                  onChange({ ...value, flow: next, callback: '' })
                  void copy(next.authUrl)
                },
              })
            }
          >
            {flow ? <RotateCcw /> : <Link2 />}
            {flow ? t('New link') : t('Copy authorization link')}
          </Button>
        </div>
      </Step>
      <Step n={2} title={t('Approve it on Suno')}>
        <p className='text-xs text-muted-foreground'>
          {t(
            'Open the link in the browser signed in to this Suno account and approve. The browser then goes to an address starting with http://localhost; that page not loading is expected.'
          )}
        </p>
      </Step>
      <Step n={3} title={t('Paste the callback URL or code')}>
        <Textarea
          id={`${idPrefix}-callback`}
          rows={3}
          className='font-mono text-xs break-all'
          placeholder={t(
            'The whole address (http://localhost:…/callback?code=…), or just the code'
          )}
          value={value.callback}
          disabled={!flow}
          onChange={(e) => onChange({ ...value, callback: e.target.value })}
          aria-invalid={problem !== null}
          autoComplete='off'
          spellCheck={false}
        />
        {problem ? (
          <p className='text-xs text-destructive'>
            {problem === 'state'
              ? t(
                  'This address belongs to another link. Copy a new link and try again.'
                )
              : problem === 'denied'
                ? t('Access was not approved on Suno.')
                : t('No code in this address.')}
          </p>
        ) : (
          <p className='text-xs text-muted-foreground'>
            {t(
              'The server swaps the code for tokens when you add the account.'
            )}
          </p>
        )}
      </Step>
    </ol>
  )
}
