import { Fragment } from 'react'
import { Link, useLocation } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'
import {
  Breadcrumb,
  BreadcrumbItem,
  BreadcrumbLink,
  BreadcrumbList,
  BreadcrumbPage,
  BreadcrumbSeparator,
} from '@/components/ui/breadcrumb'
import { breadcrumbTrail } from './breadcrumb-trail'
import { sidebarData } from './data/sidebar-data'

/** The top bar's trail to the current page. Phones show only the page. */
export function AppBreadcrumbs() {
  const { t } = useTranslation()
  const pathname = useLocation({ select: (location) => location.pathname })
  const trail = breadcrumbTrail(sidebarData.navGroups, pathname)
  if (!trail.length) return null

  return (
    <Breadcrumb className='min-w-0'>
      <BreadcrumbList className='flex-nowrap'>
        {trail.map((crumb, index) => {
          const last = index === trail.length - 1
          let content = (
            <BreadcrumbPage className='truncate'>
              {t(crumb.title)}
            </BreadcrumbPage>
          )
          if (!last) {
            content = crumb.url ? (
              <BreadcrumbLink asChild className='truncate'>
                <Link to={crumb.url}>{t(crumb.title)}</Link>
              </BreadcrumbLink>
            ) : (
              <span className='truncate'>{t(crumb.title)}</span>
            )
          }
          return (
            <Fragment key={crumb.title}>
              <BreadcrumbItem
                className={cn('min-w-0', !last && 'hidden sm:inline-flex')}
              >
                {content}
              </BreadcrumbItem>
              {!last && <BreadcrumbSeparator className='hidden sm:block' />}
            </Fragment>
          )
        })}
      </BreadcrumbList>
    </Breadcrumb>
  )
}
