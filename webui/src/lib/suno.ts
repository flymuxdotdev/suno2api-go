import { msg } from '@/i18n/msg'

/** A kind of Suno task: generate, extend, cover, stems… */
export type SunoOperation =
  | 'generate'
  | 'extend'
  | 'cover'
  | 'remaster'
  | 'stems'
  | 'lyrics'
  | 'export'

export const SUNO_OPERATIONS: SunoOperation[] = [
  'generate',
  'extend',
  'cover',
  'remaster',
  'stems',
  'lyrics',
  'export',
]

/** Translate with t() where shown. */
export const OPERATION_LABELS: Record<SunoOperation, string> = {
  generate: msg('Generate'),
  extend: msg('Extend'),
  cover: msg('Cover'),
  remaster: msg('Remaster'),
  stems: msg('Stems'),
  lyrics: msg('Lyrics'),
  export: msg('Export'),
}
