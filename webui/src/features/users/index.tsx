import { getRouteApi } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'
import { AppHeader } from '@/components/layout/app-header'
import { SectionPage } from '@/components/layout/section-page'
import { UsersDialogs } from './components/users-dialogs'
import { UsersPrimaryButtons } from './components/users-primary-buttons'
import { UsersProvider } from './components/users-provider'
import { UsersTable } from './components/users-table'

const route = getRouteApi('/_authenticated/users/')

export function Users() {
  const { t } = useTranslation()
  const search = route.useSearch()
  const navigate = route.useNavigate()

  return (
    <UsersProvider>
      <AppHeader />

      <SectionPage
        fixed
        title={t('User Management')}
        actions={<UsersPrimaryButtons />}
      >
        <UsersTable search={search} navigate={navigate} />
      </SectionPage>

      <UsersDialogs />
    </UsersProvider>
  )
}
