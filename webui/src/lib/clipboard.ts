import i18n from '@/i18n/config'
import { toast } from 'sonner'

/**
 * Copies text and confirms with a toast. When the browser refuses (no
 * permission, insecure context) the text is shown instead, to copy by hand.
 */
export async function copyText(text: string) {
  try {
    await navigator.clipboard.writeText(text)
    toast.success(i18n.t('Copied.'))
  } catch {
    toast.error(text)
  }
}
