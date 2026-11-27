import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import type { AccountAuthType } from '../data/types'
import { type CredentialDraft, parseCredentialExport } from '../lib/credentials'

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
}

/**
 * The credential inputs for an OAuth account (the suno.com web session
 * __client cookie or exporter JSON).
 */
export function CredentialFields({
  value,
  onChange,
  idPrefix,
}: CredentialFieldsProps) {
  const { t } = useTranslation()
  const set = (patch: Partial<CredentialDraft>) =>
    onChange({ ...value, ...patch })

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
