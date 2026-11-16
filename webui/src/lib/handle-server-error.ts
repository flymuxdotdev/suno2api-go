import { toast } from 'sonner'
import { apiErrorMessage } from '@/lib/api-error'

/** Toast a translated message for an error thrown by the API client. */
export function handleServerError(error: unknown) {
  if (import.meta.env.DEV) {
    // eslint-disable-next-line no-console
    console.log(error)
  }

  toast.error(apiErrorMessage(error))
}
