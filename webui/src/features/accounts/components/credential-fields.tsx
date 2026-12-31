import type { ReactNode } from 'react'
import { ACCOUNT_POOL_DOCS } from '@/config/sponsors'
import { ExternalLink } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { PasswordInput } from '@/components/password-input'
import type { AccountAuthType } from '../data/types'
import {
  type CredentialDraft,
  normalizeV0BaseUrl,
  parseCredentialExport,
} from '../lib/credentials'

/** A labelled form row: bold label, red asterisk when required, hint below. */
export function Field({
  id,
  label,
  required,
  action,
  hint,
  children,
}: {
  id?: string
  label: string
  required?: boolean
  action?: ReactNode
  hint?: string
  children: ReactNode
}) {
  return (
    <div className='space-y-2'>
      <div className='flex items-center justify-between gap-2'>
        <Label htmlFor={id} className='text-sm font-semibold'>
          {label}
          {required && <span className='text-destructive'>*</span>}
        </Label>
        {action}
      </div>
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
  showUpstreamDocsLink?: boolean
}

/**
 * Credential inputs for either an OAuth account (Clerk __client cookie) or a
 * /v0 API Key account (Base URL + Bearer API Key).
 */
export function CredentialFields({
  type,
  value,
  onChange,
  idPrefix,
  showUpstreamDocsLink = false,
}: CredentialFieldsProps) {
  const { t, i18n } = useTranslation()
  const set = (patch: Partial<CredentialDraft>) =>
    onChange({ ...value, ...patch })

  if (type === 'v0') {
    const trimmedApiKey = value.apiKey.trim()
    const keyInvalid = trimmedApiKey !== '' && /\s/.test(trimmedApiKey)
    const parsedUrl = normalizeV0BaseUrl(value.baseUrl)
    const baseUrlInvalid = value.baseUrl.trim() !== '' && parsedUrl === null
    return (
      <div className='space-y-4'>
        <Field
          id={`${idPrefix}-base-url`}
          label={t('Base URL')}
          required
          action={
            showUpstreamDocsLink && (
              <a
                href={
                  ACCOUNT_POOL_DOCS[
                    i18n.resolvedLanguage === 'zh' ? 'zh' : 'en'
                  ]
                }
                target='_blank'
                rel='noopener noreferrer'
                className='inline-flex items-center gap-1 text-xs font-normal text-muted-foreground hover:text-foreground hover:underline'
              >
                {t('Need a compatible upstream?')}
                <ExternalLink className='size-3' />
              </a>
            )
          }
          hint={t(
            'Enter the root URL of any instance or gateway compatible with the Suno2API /v0 protocol.'
          )}
        >
          <Input
            id={`${idPrefix}-base-url`}
            type='url'
            className='font-mono text-xs'
            placeholder='https://your-suno2api-host.com'
            value={value.baseUrl}
            onChange={(e) => set({ baseUrl: e.target.value })}
            aria-invalid={baseUrlInvalid}
            autoComplete='off'
            spellCheck={false}
          />
          {baseUrlInvalid && (
            <p className='text-xs text-destructive'>
              {t('Enter a valid http:// or https:// base URL.')}
            </p>
          )}
          {parsedUrl?.strippedV0 && (
            <p className='text-xs text-muted-foreground'>
              {t('Trailing /v0 will be stripped automatically ({{url}}).', {
                url: parsedUrl.normalized,
              })}
            </p>
          )}
        </Field>
        <Field
          id={`${idPrefix}-api-key`}
          label={t('API Key')}
          required
          hint={t(
            'Stored encrypted at rest and never returned in plaintext after saving.'
          )}
        >
          <PasswordInput
            id={`${idPrefix}-api-key`}
            className='font-mono text-xs'
            placeholder={t('Enter the upstream API key')}
            value={value.apiKey}
            onChange={(e) => set({ apiKey: e.target.value })}
            aria-invalid={keyInvalid}
            aria-describedby={
              keyInvalid ? `${idPrefix}-api-key-error` : undefined
            }
            autoComplete='new-password'
            spellCheck={false}
          />
          {keyInvalid && (
            <p
              id={`${idPrefix}-api-key-error`}
              role='alert'
              className='text-xs text-destructive'
            >
              {t('API keys cannot contain spaces or line breaks.')}
            </p>
          )}
        </Field>
      </div>
    )
  }

  return (
    <Field
      id={`${idPrefix}-token`}
      label='Refresh Token'
      required
      hint={t('The __client cookie from suno.com, or paste the exporter JSON.')}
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
              sessionId: parsed.sessionId,
            })
          else set({ refreshToken: e.target.value, sessionId: '' })
        }}
        autoComplete='off'
        spellCheck={false}
      />
    </Field>
  )
}
