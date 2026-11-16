import { createFileRoute, redirect } from '@tanstack/react-router'
import { isUnauthorized } from '@/lib/api-error'
import { ensureMe } from '@/lib/session'
import { AuthenticatedLayout } from '@/components/layout/authenticated-layout'

export const Route = createFileRoute('/_authenticated')({
  // Every page below needs a session: load `me` first (cached afterwards)
  // and send anonymous visitors to sign-in, remembering where they went.
  beforeLoad: async ({ context, location }) => {
    try {
      await ensureMe(context.queryClient)
    } catch (error) {
      if (isUnauthorized(error)) {
        throw redirect({
          to: '/sign-in',
          search: { redirect: location.href },
        })
      }
      throw error
    }
  },
  component: AuthenticatedLayout,
})
