import type { ReactNode, SVGProps } from 'react'

type NavIconProps = SVGProps<SVGSVGElement>

function SolidIcon({
  children,
  className,
  ...props
}: NavIconProps & { children: ReactNode }) {
  return (
    <svg
      viewBox='0 0 24 24'
      fill='currentColor'
      aria-hidden='true'
      className={className}
      {...props}
    >
      {children}
    </svg>
  )
}

/** Overview / Dashboard — 4-tile solid grid */
export function OverviewIcon(props: NavIconProps) {
  return (
    <SolidIcon {...props}>
      <rect x='3' y='3' width='8' height='8' rx='2' />
      <rect x='13' y='3' width='8' height='8' rx='2' />
      <rect x='3' y='13' width='8' height='8' rx='2' />
      <rect x='13' y='13' width='8' height='8' rx='2' />
    </SolidIcon>
  )
}

/** Usage logs — solid receipt with line cutouts */
export function UsageLogsIcon(props: NavIconProps) {
  return (
    <SolidIcon {...props}>
      <path
        fillRule='evenodd'
        clipRule='evenodd'
        d='M5.75 2.5A1.75 1.75 0 0 0 4 4.25v16.17a.75.75 0 0 0 1.18.61L7.5 19.4l2.25 1.58a.75.75 0 0 0 .86 0L12 20l1.39.98a.75.75 0 0 0 .86 0l2.25-1.58 2.32 1.63a.75.75 0 0 0 1.18-.61V4.25A1.75 1.75 0 0 0 18.25 2.5H5.75ZM8.25 7.5a.75.75 0 0 0 0 1.5h7.5a.75.75 0 0 0 0-1.5h-7.5Zm0 4a.75.75 0 0 0 0 1.5h4.5a.75.75 0 0 0 0-1.5h-4.5Z'
      />
    </SolidIcon>
  )
}

/** Accounts — solid stacked server racks with status cutouts */
export function AccountsIcon(props: NavIconProps) {
  return (
    <SolidIcon {...props}>
      <path
        fillRule='evenodd'
        clipRule='evenodd'
        d='M4.5 3.5A2.25 2.25 0 0 0 2.25 5.75v3.5A2.25 2.25 0 0 0 4.5 11.5h15a2.25 2.25 0 0 0 2.25-2.25v-3.5A2.25 2.25 0 0 0 19.5 3.5h-15Zm2.25 2.75a1.25 1.25 0 1 0 0 2.5 1.25 1.25 0 0 0 0-2.5Zm4.5.5a.75.75 0 0 0 0 1.5h6a.75.75 0 0 0 0-1.5h-6Z'
      />
      <path
        fillRule='evenodd'
        clipRule='evenodd'
        d='M4.5 13A2.25 2.25 0 0 0 2.25 15.25v3.5A2.25 2.25 0 0 0 4.5 21h15a2.25 2.25 0 0 0 2.25-2.25v-3.5A2.25 2.25 0 0 0 19.5 13h-15Zm2.25 2.75a1.25 1.25 0 1 0 0 2.5 1.25 1.25 0 0 0 0-2.5Zm4.5.5a.75.75 0 0 0 0 1.5h6a.75.75 0 0 0 0-1.5h-6Z'
      />
    </SolidIcon>
  )
}

/** API keys — solid key */
export function ApiKeysIcon(props: NavIconProps) {
  return (
    <SolidIcon {...props}>
      <path
        fillRule='evenodd'
        clipRule='evenodd'
        d='M8.5 5.5a5.5 5.5 0 1 0 4.92 7.95h2.33l1.25-1.25 1.25 1.25 1.25-1.25 1.5 1.5a.75.75 0 0 0 1.28-.53v-2.67a.75.75 0 0 0-.75-.75h-8.11A5.5 5.5 0 0 0 8.5 5.5Zm-1.25 4.25a1.25 1.25 0 1 0 0 2.5 1.25 1.25 0 0 0 0-2.5Z'
      />
    </SolidIcon>
  )
}

/** Groups — solid stacked folder */
export function GroupsIcon(props: NavIconProps) {
  return (
    <SolidIcon {...props}>
      <path d='M3.75 4.5A2.25 2.25 0 0 0 1.5 6.75v10.5A2.25 2.25 0 0 0 3.75 19.5h16.5a2.25 2.25 0 0 0 2.25-2.25v-7.5A2.25 2.25 0 0 0 20.25 7.5h-7.82a1.75 1.75 0 0 1-1.36-.65L9.82 5.3A2.25 2.25 0 0 0 8.07 4.5H3.75Z' />
    </SolidIcon>
  )
}

/** Proxies — solid compass/routing globe disc */
export function ProxiesIcon(props: NavIconProps) {
  return (
    <SolidIcon {...props}>
      <path
        fillRule='evenodd'
        clipRule='evenodd'
        d='M12 2.25a9.75 9.75 0 1 0 0 19.5 9.75 9.75 0 0 0 0-19.5Zm4.17 5.58a.75.75 0 0 1 .18.78l-1.92 5.12a1.5 1.5 0 0 1-.88.88l-5.12 1.92a.75.75 0 0 1-.96-.96l1.92-5.12a1.5 1.5 0 0 1 .88-.88l5.12-1.92a.75.75 0 0 1 .78.18ZM12 10.75a1.25 1.25 0 1 0 0 2.5 1.25 1.25 0 0 0 0-2.5Z'
      />
    </SolidIcon>
  )
}

/** Users — solid dual-person silhouette */
export function UsersIcon(props: NavIconProps) {
  return (
    <SolidIcon {...props}>
      <circle cx='9.25' cy='7.5' r='3.5' />
      <path d='M2.5 18.75c0-3.1 3.02-5.25 6.75-5.25s6.75 2.15 6.75 5.25c0 .69-.56 1.25-1.25 1.25H3.75c-.69 0-1.25-.56-1.25-1.25Z' />
      <circle cx='16.5' cy='8.5' r='2.5' />
      <path d='M16.9 13.75c2.55.3 4.6 1.98 4.6 4.5 0 .69-.56 1.25-1.25 1.25h-2.85c.07-.24.1-.5.1-.75 0-1.93-.75-3.65-1.95-4.92.44-.08.9-.12 1.35-.08Z' />
    </SolidIcon>
  )
}

/** Roles — solid shield with check cutout */
export function RolesIcon(props: NavIconProps) {
  return (
    <SolidIcon {...props}>
      <path
        fillRule='evenodd'
        clipRule='evenodd'
        d='M12.66 2.2a1.75 1.75 0 0 0-1.32 0L4.4 5.02A1.75 1.75 0 0 0 3.3 6.64v4.78c0 5.08 3.36 8.8 8.18 10.46a1.75 1.75 0 0 0 1.04 0c4.82-1.66 8.18-5.38 8.18-10.46V6.64a1.75 1.75 0 0 0-1.1-1.62L12.66 2.2Zm3.37 7.33a.75.75 0 0 0-1.06-1.06l-3.97 3.97-1.47-1.47a.75.75 0 0 0-1.06 1.06l2 2a.75.75 0 0 0 1.06 0l4.5-4.5Z'
      />
    </SolidIcon>
  )
}

/** System settings — solid cogwheel with center cutout */
export function SettingsIcon(props: NavIconProps) {
  return (
    <SolidIcon {...props}>
      <path
        fillRule='evenodd'
        clipRule='evenodd'
        d='M10.56 2.5a1.5 1.5 0 0 0-1.47 1.2l-.32 1.6a7.4 7.4 0 0 0-1.6.92l-1.54-.54a1.5 1.5 0 0 0-1.8.67L2.4 8.85a1.5 1.5 0 0 0 .35 1.88l1.24 1.05a7.6 7.6 0 0 0 0 1.84l-1.24 1.05a1.5 1.5 0 0 0-.35 1.88l1.43 2.5a1.5 1.5 0 0 0 1.8.67l1.54-.54c.5.36 1.04.67 1.6.92l.32 1.6a1.5 1.5 0 0 0 1.47 1.2h2.88a1.5 1.5 0 0 0 1.47-1.2l.32-1.6c.56-.25 1.1-.56 1.6-.92l1.54.54a1.5 1.5 0 0 0 1.8-.67l1.43-2.5a1.5 1.5 0 0 0-.35-1.88l-1.24-1.05a7.6 7.6 0 0 0 0-1.84l1.24-1.05a1.5 1.5 0 0 0 .35-1.88l-1.43-2.5a1.5 1.5 0 0 0-1.8-.67l-1.54.54a7.4 7.4 0 0 0-1.6-.92l-.32-1.6a1.5 1.5 0 0 0-1.47-1.2h-2.88ZM12 9a3 3 0 1 0 0 6 3 3 0 0 0 0-6Z'
      />
    </SolidIcon>
  )
}

/** Home — solid house with arched door cutout */
export function HomeIcon(props: NavIconProps) {
  return (
    <SolidIcon {...props}>
      <path
        fillRule='evenodd'
        clipRule='evenodd'
        d='M11.03 3.24a1.5 1.5 0 0 1 1.94 0l7.5 6.43A1.5 1.5 0 0 1 21 10.81v8.44A1.75 1.75 0 0 1 19.25 21h-4.5a.75.75 0 0 1-.75-.75v-4.5a2 2 0 1 0-4 0v4.5a.75.75 0 0 1-.75.75h-4.5A1.75 1.75 0 0 1 3 19.25v-8.44c0-.44.19-.86.53-1.14l7.5-6.43Z'
      />
    </SolidIcon>
  )
}

/** Docs — solid open book matching sidebar solid weight */
export function DocsIcon(props: NavIconProps) {
  return (
    <SolidIcon {...props}>
      <path d='M11.25 6.13A4.75 4.75 0 0 0 7.25 4H4.5A2 2 0 0 0 2.5 6v11.5a2 2 0 0 0 2 2h3.15c1.38 0 2.66.48 3.6 1.32V6.13Z' />
      <path d='M12.75 20.82c.94-.84 2.22-1.32 3.6-1.32h3.15a2 2 0 0 0 2-2V6a2 2 0 0 0-2-2h-2.75a4.75 4.75 0 0 0-4 2.13v14.69Z' />
    </SolidIcon>
  )
}

/** Moon — solid crescent moon for theme toggle */
export function MoonIcon(props: NavIconProps) {
  return (
    <SolidIcon {...props}>
      <path d='M12.35 2.75a.85.85 0 0 1 .48 1.48A7.25 7.25 0 0 0 19.77 15.2a.85.85 0 0 1 1.07 1.11A9.25 9.25 0 1 1 11.4 2.94c.31-.13.64-.19.95-.19Z' />
    </SolidIcon>
  )
}

/** Sun — solid disc with pill rays for theme toggle */
export function SunIcon(props: NavIconProps) {
  return (
    <SolidIcon {...props}>
      <circle cx='12' cy='12' r='4.75' />
      <rect x='11' y='2' width='2' height='3.2' rx='1' />
      <rect x='11' y='18.8' width='2' height='3.2' rx='1' />
      <rect x='2' y='11' width='3.2' height='2' rx='1' />
      <rect x='18.8' y='11' width='3.2' height='2' rx='1' />
      <rect
        x='4.6'
        y='4.6'
        width='2.2'
        height='3.1'
        rx='1.1'
        transform='rotate(-45 5.7 6.15)'
      />
      <rect
        x='17.2'
        y='16.3'
        width='2.2'
        height='3.1'
        rx='1.1'
        transform='rotate(-45 18.3 17.85)'
      />
      <rect
        x='17.2'
        y='4.6'
        width='2.2'
        height='3.1'
        rx='1.1'
        transform='rotate(45 18.3 6.15)'
      />
      <rect
        x='4.6'
        y='16.3'
        width='2.2'
        height='3.1'
        rx='1.1'
        transform='rotate(45 5.7 17.85)'
      />
    </SolidIcon>
  )
}
