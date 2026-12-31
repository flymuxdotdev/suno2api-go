import i18n from '@/i18n/config'

export type AceModelMappingRow = {
  id: string
  from: string
  to: string
}

let rowSeq = 0
export function nextAceMappingRowId() {
  rowSeq += 1
  return `ace-mm-${rowSeq}`
}

export function mappingToRows(
  mapping: Record<string, string> | undefined
): AceModelMappingRow[] {
  if (!mapping) return []
  return Object.entries(mapping).map(([from, to]) => ({
    id: nextAceMappingRowId(),
    from,
    to,
  }))
}

export function rowsToMapping(rows: AceModelMappingRow[]): {
  mapping: Record<string, string>
  error: string | null
} {
  const mapping: Record<string, string> = {}
  const seen = new Set<string>()
  for (const r of rows) {
    const from = r.from.trim()
    const to = r.to.trim()
    if (!from && !to) continue
    if (!from || !to) {
      return {
        mapping: {},
        error: i18n.t(
          'Each model mapping rule needs both a source and a target model.'
        ),
      }
    }
    const lower = from.toLowerCase()
    if (seen.has(lower)) {
      return {
        mapping: {},
        error: i18n.t('Duplicate model mapping source: {{source}}.', {
          source: from,
        }),
      }
    }
    seen.add(lower)
    mapping[from] = to
  }
  return { mapping, error: null }
}

export type ParsedAceCredential = {
  refreshToken: string
  accessToken?: string
}

function extractCredFromObject(obj: unknown): ParsedAceCredential | null {
  if (!obj || typeof obj !== 'object') return null
  const rec = obj as Record<string, unknown>
  const nested =
    rec.credentials && typeof rec.credentials === 'object'
      ? (rec.credentials as Record<string, unknown>)
      : rec
  const rt = String(
    nested.refreshToken ??
      nested.refresh_token ??
      nested.ace_rt ??
      nested.aceRt ??
      ''
  ).trim()
  if (!rt) return null
  const at = String(
    nested.accessToken ??
      nested.access_token ??
      nested.ace_at ??
      nested.aceAt ??
      ''
  ).trim()
  return { refreshToken: rt, ...(at ? { accessToken: at } : {}) }
}

export function parseAceBatchInput(text: string): {
  accounts: ParsedAceCredential[]
  invalid: number
} {
  const trimmed = text.trim()
  if (!trimmed) return { accounts: [], invalid: 0 }

  if (trimmed.startsWith('[') || trimmed.startsWith('{')) {
    try {
      const parsed = JSON.parse(trimmed) as unknown
      if (Array.isArray(parsed)) {
        const accounts: ParsedAceCredential[] = []
        let invalid = 0
        for (const item of parsed) {
          const cred = extractCredFromObject(item)
          if (cred) accounts.push(cred)
          else invalid++
        }
        return { accounts, invalid }
      }
      const single = extractCredFromObject(parsed)
      if (single) return { accounts: [single], invalid: 0 }
    } catch {
      // Fall through to line-by-line parsing.
    }
  }

  const accounts: ParsedAceCredential[] = []
  let invalid = 0
  for (const rawLine of trimmed.split(/\r?\n/)) {
    const line = rawLine.trim()
    if (!line || line.startsWith('#')) continue
    if (line.startsWith('{')) {
      try {
        const cred = extractCredFromObject(JSON.parse(line))
        if (cred) accounts.push(cred)
        else invalid++
      } catch {
        invalid++
      }
      continue
    }
    if (line.includes('ace_rt=')) {
      const rtMatch = line.match(/(?:^|[;\s])ace_rt=([^;\s]+)/)
      const atMatch = line.match(/(?:^|[;\s])ace_at=([^;\s]+)/)
      if (rtMatch?.[1]) {
        accounts.push({
          refreshToken: rtMatch[1].trim(),
          ...(atMatch?.[1] ? { accessToken: atMatch[1].trim() } : {}),
        })
      } else {
        invalid++
      }
      continue
    }
    if (!/\s/.test(line) && line.length >= 16) {
      accounts.push({ refreshToken: line })
    } else {
      invalid++
    }
  }
  return { accounts, invalid }
}
