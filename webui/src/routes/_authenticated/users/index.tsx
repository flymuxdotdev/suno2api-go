import z from 'zod'
import { createFileRoute } from '@tanstack/react-router'
import { requirePermission } from '@/lib/session'
import { Users } from '@/features/users'

// Mirrors the query parameters of GET /api/admin/users.
const usersSearchSchema = z.object({
  page: z.number().int().min(1).optional().catch(undefined),
  pageSize: z.number().int().min(1).max(100).optional().catch(undefined),
  q: z.string().optional().catch(undefined),
  status: z.enum(['active', 'disabled']).optional().catch(undefined),
  roleId: z.string().optional().catch(undefined),
})

export const Route = createFileRoute('/_authenticated/users/')({
  validateSearch: usersSearchSchema,
  beforeLoad: ({ context }) =>
    requirePermission(context.queryClient, 'user:read'),
  component: Users,
})
