import { z } from 'zod'
import { createFileRoute } from '@tanstack/react-router'
import { Otp } from '@/features/auth/otp'

// Second sign-in step for accounts with 2FA (after login → totp_required).
export const Route = createFileRoute('/(auth)/otp')({
  validateSearch: z.object({
    redirect: z.string().optional().catch(undefined),
  }),
  component: Otp,
})
