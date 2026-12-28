import { type ReactNode } from 'react'
import { Link, useLocation } from '@tanstack/react-router'
import { ChevronRight } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import {
  SidebarGroup,
  SidebarGroupLabel,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarMenuSub,
  SidebarMenuSubButton,
  SidebarMenuSubItem,
  useSidebar,
} from '@/components/ui/sidebar'
import { Badge } from '../ui/badge'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '../ui/dropdown-menu'
import {
  type NavCollapsible,
  type NavItem,
  type NavLink,
  type NavGroup as NavGroupProps,
} from './types'

const navButtonClass =
  'h-[38px] gap-2.5 rounded-control px-3.5 text-xs font-medium text-muted-foreground transition-colors hover:bg-surface hover:text-foreground focus-visible:border-focus-border focus-visible:ring-2 focus-visible:ring-focus-ring data-[active=true]:bg-surface-elevated data-[active=true]:font-medium data-[active=true]:text-foreground dark:data-[active=true]:bg-surface group-data-[collapsible=icon]:mx-auto group-data-[collapsible=icon]:size-9! group-data-[collapsible=icon]:justify-center group-data-[collapsible=icon]:gap-0 group-data-[collapsible=icon]:p-0! group-data-[collapsible=icon]:[&>span]:sr-only'

export function NavGroup({
  title,
  items,
  showDivider = false,
}: NavGroupProps & { showDivider?: boolean }) {
  const { t } = useTranslation()
  const { state, isMobile } = useSidebar()
  const href = useLocation({ select: (location) => location.href })
  const collapsed = state === 'collapsed' && !isMobile

  return (
    <SidebarGroup className='px-2.5 py-0 not-first:pt-2.5 group-data-[collapsible=icon]:not-first:pt-2'>
      {collapsed
        ? showDivider && (
            <div
              className='mx-auto mb-2 h-px w-6 bg-sidebar-border/70'
              aria-hidden='true'
            />
          )
        : title && (
            <SidebarGroupLabel className='h-6 px-3.5 text-[11px] font-medium tracking-[0.03em] text-muted-foreground/75 select-none'>
              {t(title)}
            </SidebarGroupLabel>
          )}
      <SidebarMenu className='gap-0.5'>
        {items.map((item) => {
          const key = `${item.title}-${item.url}`

          if (!item.items)
            return (
              <SidebarMenuLink
                key={key}
                item={item}
                href={href}
                collapsed={collapsed}
              />
            )

          if (collapsed)
            return (
              <SidebarMenuCollapsedDropdown key={key} item={item} href={href} />
            )

          return <SidebarMenuCollapsible key={key} item={item} href={href} />
        })}
      </SidebarMenu>
    </SidebarGroup>
  )
}

function NavBadge({ children }: { children: ReactNode }) {
  return (
    <Badge className='rounded-full px-1.5 py-0 text-xs group-data-[collapsible=icon]:hidden'>
      {children}
    </Badge>
  )
}

function SidebarMenuLink({
  item,
  href,
  collapsed,
}: {
  item: NavLink
  href: string
  collapsed: boolean
}) {
  const { t } = useTranslation()
  const { setOpenMobile } = useSidebar()
  const active = checkIsActive(href, item)
  return (
    <SidebarMenuItem>
      <SidebarMenuButton
        asChild
        isActive={active}
        tooltip={t(item.title)}
        className={navButtonClass}
      >
        <Link
          to={item.url}
          aria-current={active ? 'page' : undefined}
          aria-label={collapsed ? t(item.title) : undefined}
          onClick={() => setOpenMobile(false)}
        >
          {item.icon && <item.icon aria-hidden='true' />}
          <span className={cn(collapsed && 'sr-only')}>{t(item.title)}</span>
          {!collapsed && item.badge && <NavBadge>{item.badge}</NavBadge>}
        </Link>
      </SidebarMenuButton>
    </SidebarMenuItem>
  )
}

function SidebarMenuCollapsible({
  item,
  href,
}: {
  item: NavCollapsible
  href: string
}) {
  const { t } = useTranslation()
  const { setOpenMobile } = useSidebar()
  return (
    <Collapsible
      asChild
      defaultOpen={checkIsActive(href, item, true)}
      className='group/collapsible'
    >
      <SidebarMenuItem>
        <CollapsibleTrigger asChild>
          <SidebarMenuButton tooltip={t(item.title)} className={navButtonClass}>
            {item.icon && <item.icon aria-hidden='true' />}
            <span className='flex-1 truncate'>{t(item.title)}</span>
            {item.badge && <NavBadge>{item.badge}</NavBadge>}
            <ChevronRight
              className='ms-auto size-3.5 opacity-50 transition-transform duration-200 group-data-[collapsible=icon]:hidden group-data-[state=open]/collapsible:rotate-90 rtl:rotate-180'
              aria-hidden='true'
            />
          </SidebarMenuButton>
        </CollapsibleTrigger>
        <CollapsibleContent className='CollapsibleContent'>
          <SidebarMenuSub className='ms-[22px] me-0 gap-0.5 border-s border-sidebar-border/70 ps-2 pe-0 pt-1'>
            {item.items.map((subItem) => {
              const active = checkIsActive(href, subItem)
              return (
                <SidebarMenuSubItem key={subItem.title}>
                  <SidebarMenuSubButton
                    asChild
                    isActive={active}
                    className='h-8 rounded-[10px] px-2.5 text-xs font-medium text-muted-foreground transition-colors hover:bg-surface hover:text-foreground data-[active=true]:bg-surface-elevated data-[active=true]:text-foreground dark:data-[active=true]:bg-surface'
                  >
                    <Link
                      to={subItem.url}
                      aria-current={active ? 'page' : undefined}
                      onClick={() => setOpenMobile(false)}
                    >
                      {subItem.icon && <subItem.icon aria-hidden='true' />}
                      <span>{t(subItem.title)}</span>
                      {subItem.badge && <NavBadge>{subItem.badge}</NavBadge>}
                    </Link>
                  </SidebarMenuSubButton>
                </SidebarMenuSubItem>
              )
            })}
          </SidebarMenuSub>
        </CollapsibleContent>
      </SidebarMenuItem>
    </Collapsible>
  )
}

function SidebarMenuCollapsedDropdown({
  item,
  href,
}: {
  item: NavCollapsible
  href: string
}) {
  const { t } = useTranslation()
  return (
    <SidebarMenuItem>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <SidebarMenuButton
            tooltip={t(item.title)}
            isActive={checkIsActive(href, item)}
            aria-label={t(item.title)}
            className={navButtonClass}
          >
            {item.icon && <item.icon aria-hidden='true' />}
            <span className='sr-only'>{t(item.title)}</span>
          </SidebarMenuButton>
        </DropdownMenuTrigger>
        <DropdownMenuContent
          side='right'
          align='start'
          sideOffset={6}
          className='min-w-44'
        >
          <DropdownMenuLabel className='text-xs text-muted-foreground'>
            {t(item.title)} {item.badge ? `(${item.badge})` : ''}
          </DropdownMenuLabel>
          <DropdownMenuSeparator />
          {item.items.map((sub) => {
            const active = checkIsActive(href, sub)
            return (
              <DropdownMenuItem key={`${sub.title}-${sub.url}`} asChild>
                <Link
                  to={sub.url}
                  aria-current={active ? 'page' : undefined}
                  className={cn(
                    active && 'bg-accent font-medium text-accent-foreground'
                  )}
                >
                  {sub.icon && (
                    <sub.icon className='size-4' aria-hidden='true' />
                  )}
                  <span className='max-w-52 text-wrap'>{t(sub.title)}</span>
                  {sub.badge && (
                    <span className='ms-auto text-xs'>{sub.badge}</span>
                  )}
                </Link>
              </DropdownMenuItem>
            )
          })}
        </DropdownMenuContent>
      </DropdownMenu>
    </SidebarMenuItem>
  )
}

function checkIsActive(href: string, item: NavItem, mainNav = false) {
  return (
    href === item.url || // /endpint?search=param
    href.split('?')[0] === item.url || // endpoint
    !!item?.items?.filter((i) => i.url === href).length || // if child nav is active
    (mainNav &&
      href.split('/')[1] !== '' &&
      href.split('/')[1] === item?.url?.split('/')[1])
  )
}
