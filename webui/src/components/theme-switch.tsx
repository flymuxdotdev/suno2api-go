import { Check, MoonIcon, SunIcon } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'
import { useTheme } from '@/context/theme-provider'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'

type ThemeSwitchProps = {
  side?: 'top' | 'right' | 'bottom' | 'left'
  align?: 'start' | 'center' | 'end'
  className?: string
}

/**
 * Target-state theme toggle: shows Moon in light mode and Sun in dark mode.
 */
export function ThemeSwitch({
  side = 'top',
  align = 'center',
  className,
}: ThemeSwitchProps = {}) {
  const { t } = useTranslation()
  const { theme, resolvedTheme, setTheme } = useTheme()
  const isDark = resolvedTheme === 'dark'

  return (
    <DropdownMenu modal={false}>
      <DropdownMenuTrigger asChild>
        <Button
          variant='ghost'
          size='icon'
          className={cn(
            'relative size-8 rounded-control text-muted-foreground hover:bg-foreground/5 hover:text-foreground',
            className
          )}
          title={t('Toggle theme')}
        >
          <SunIcon
            strokeWidth={1.9}
            className={cn(
              'size-4 transition-transform duration-200',
              isDark ? 'scale-100 rotate-0' : 'scale-0 -rotate-90'
            )}
            aria-hidden='true'
          />
          <MoonIcon
            strokeWidth={1.9}
            className={cn(
              'absolute size-4 transition-transform duration-200',
              isDark ? 'scale-0 rotate-90' : 'scale-100 rotate-0'
            )}
            aria-hidden='true'
          />
          <span className='sr-only'>{t('Toggle theme')}</span>
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent side={side} align={align}>
        <DropdownMenuItem onClick={() => setTheme('light')}>
          {t('Light')}
          <Check
            size={14}
            className={cn('ms-auto', theme !== 'light' && 'hidden')}
          />
        </DropdownMenuItem>
        <DropdownMenuItem onClick={() => setTheme('dark')}>
          {t('Dark')}
          <Check
            size={14}
            className={cn('ms-auto', theme !== 'dark' && 'hidden')}
          />
        </DropdownMenuItem>
        <DropdownMenuItem onClick={() => setTheme('system')}>
          {t('System')}
          <Check
            size={14}
            className={cn('ms-auto', theme !== 'system' && 'hidden')}
          />
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
