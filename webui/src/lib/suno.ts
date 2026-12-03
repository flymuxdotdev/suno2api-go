import { msg } from '@/i18n/msg'

/** A kind of Suno task: generate, extend, cover, stems… */
export type SunoOperation =
  | 'generate'
  | 'extend'
  | 'full_song'
  | 'infill'
  | 'add_vocals'
  | 'add_instrumental'
  | 'cover'
  | 'stems'
  | 'midi'
  | 'lyrics'
  | 'export'
  | 'upload'
  | 'midi_upload'
  | 'sounds'
  | 'speech'
  | 'test_generate'
  | 'voice_enroll'
  | 'voice_rebind'

export const SUNO_OPERATIONS: SunoOperation[] = [
  'generate',
  'extend',
  'full_song',
  'infill',
  'add_vocals',
  'add_instrumental',
  'cover',
  'stems',
  'midi',
  'lyrics',
  'export',
  'upload',
  'midi_upload',
  'sounds',
  'speech',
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
  add_vocals: msg('Add vocals'),
  add_instrumental: msg('Add instrumental'),
  cover: msg('Cover'),
  stems: msg('Stems'),
  midi: msg('MIDI'),
  lyrics: msg('Lyrics'),
  export: msg('Export'),
  upload: msg('Upload'),
  midi_upload: msg('MIDI upload'),
  sounds: msg('Sounds'),
  speech: msg('Speech'),
  test_generate: msg('Live test'),
  voice_enroll: msg('Voice enrolment'),
  voice_rebind: msg('Voice rebuild'),
}
