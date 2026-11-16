import { z } from 'zod'
import { createFileRoute } from '@tanstack/react-router'
import { VerifyEmail } from '@/features/auth/verify-email'

export const Route = createFileRoute('/(auth)/verify-email')({
  validateSearch: z.object({ token: z.string().optional().catch(undefined) }),
  component: VerifyEmail,
})
