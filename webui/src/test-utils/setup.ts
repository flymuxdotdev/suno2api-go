// Vitest setup (see `test.setupFiles` in vite.config.ts).
//
// The app detects the browser language, while tests assert on the English
// source strings, so every test file starts with the i18n instance on en.
import i18n from '@/i18n/config'
import { toast } from 'sonner'
import { afterEach } from 'vitest'

await i18n.changeLanguage('en')

// Toasts live in a module-level store; one test's toasts must not reach the next.
afterEach(() => {
  toast.dismiss()
})
