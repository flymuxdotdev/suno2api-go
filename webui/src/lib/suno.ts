import { msg } from '@/i18n/msg'

/** A kind of Suno task: generate, extend, cover, stems… */
export type SunoOperation =
  | 'generate'
  | 'extend'
  | 'full_song'
  | 'infill'
  | 'cover'
  | 'remaster'
  | 'stems'
  | 'lyrics'
  | 'export'
  | 'test_generate'
  | 'voice_enroll'
  | 'voice_rebind'

export const SUNO_OPERATIONS: SunoOperation[] = [
  'generate',
  'extend',
  'full_song',
  'infill',
  'cover',
  'remaster',
  'stems',
  'lyrics',
  'export',
  'test_generate',
  'voice_enroll',
  'voice_rebind',
]

/** Translate with t() where shown. */
export const OPERATION_LABELS: Record<SunoOperation, string> = {
  generate: msg('Generate'),
  extend: msg('Extend'),
  full_song: msg('Full song'),
  infill: msg('Infill'),
  cover: msg('Cover'),
  remaster: msg('Remaster'),
  stems: msg('Stems'),
  lyrics: msg('Lyrics'),
  export: msg('Export'),
  test_generate: msg('Live test'),
  voice_enroll: msg('Voice enrolment'),
  voice_rebind: msg('Voice rebuild'),
}
