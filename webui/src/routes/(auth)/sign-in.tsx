import { z } from 'zod'
import { createFileRoute } from '@tanstack/react-router'
import { SignIn } from '@/features/auth/sign-in'

const searchSchema = z.object({
  redirect: z.string().optional().catch(undefined),
  // Set by the single sign-on callback when it failed.
  sso_error: z.string().optional().catch(undefined),
  // The emergency way to the password form when only SSO is offered.
  password: z.coerce.number().optional().catch(undefined),
})

export const Route = createFileRoute('/(auth)/sign-in')({
  component: SignIn,
  validateSearch: searchSchema,
})
