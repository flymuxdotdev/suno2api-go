import type { MeOut } from '@/client/types.gen'
import { CalendarDays, LogIn, Mail } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { avatarColor, avatarInitial } from '@/lib/avatar'
import { useFormatDateTime } from '@/lib/format'
import { displayNameOf } from '@/lib/session'
import { Avatar, AvatarFallback } from '@/components/ui/avatar'
import { Badge } from '@/components/ui/badge'
import { Card } from '@/components/ui/card'

/** Who is signed in: avatar, name, roles and a few account facts. */
export function ProfileHeader({ me }: { me: MeOut }) {
  const { t } = useTranslation()
  const formatDateTime = useFormatDateTime()
  const { user, roles } = me
  const name = displayNameOf(user)

  const facts = [
    {
      icon: Mail,
      label: t('Email'),
      value: user.emailVerified ? t('Verified') : t('Unverified'),
    },
    {
      icon: LogIn,
      label: t('Last Sign-in'),
      value: user.lastLoginAt ? formatDateTime(user.lastLoginAt) : t('Never'),
    },
    {
      icon: CalendarDays,
      label: t('Member since'),
      value: formatDateTime(user.createdAt),
    },
  ]

  return (
    <Card className='gap-0 overflow-hidden py-0'>
      <div className='flex items-center gap-4 p-4 sm:p-5'>
        <Avatar className='size-12 rounded-xl sm:size-16 sm:rounded-2xl'>
          <AvatarFallback
            className='rounded-xl text-lg font-semibold sm:rounded-2xl sm:text-2xl'
            style={avatarColor(name)}
          >
            {avatarInitial(name)}
          </AvatarFallback>
        </Avatar>
        <div className='min-w-0 flex-1 space-y-1.5'>
          <div className='flex flex-wrap items-center gap-2'>
            <h1 className='truncate text-xl font-semibold tracking-tight sm:text-2xl'>
              {name}
            </h1>
            {roles.map((role) => (
              <Badge
                key={role.id}
                variant={role.isSuper ? 'default' : 'secondary'}
                className='rounded-full'
              >
                {role.name}
              </Badge>
            ))}
          </div>
          {/* The name falls back to the email, so only repeat it when it differs. */}
          {user.displayName && (
            <p className='truncate text-sm text-muted-foreground'>
              {user.email}
            </p>
          )}
        </div>
      </div>
      <dl className='grid divide-y border-t sm:grid-cols-3 sm:divide-x sm:divide-y-0'>
        {facts.map(({ icon: Icon, label, value }) => (
          <div key={label} className='min-w-0 space-y-1 px-4 py-3 sm:px-5'>
            <dt className='flex items-center gap-1.5 text-xs text-muted-foreground'>
              <Icon className='size-3.5' />
              {label}
            </dt>
            <dd className='truncate text-sm font-medium'>{value}</dd>
          </div>
        ))}
      </dl>
    </Card>
  )
}
