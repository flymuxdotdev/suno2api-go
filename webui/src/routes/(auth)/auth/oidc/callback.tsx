import { z } from 'zod'
import { createFileRoute } from '@tanstack/react-router'
import { OidcCallback } from '@/features/auth/oidc-callback'

const searchSchema = z.object({
  code: z.string().optional().catch(undefined),
  state: z.string().optional().catch(undefined),
  error: z.string().optional().catch(undefined),
})

export const Route = createFileRoute('/(auth)/auth/oidc/callback')({
  validateSearch: searchSchema,
  component: OidcCallback,
})
