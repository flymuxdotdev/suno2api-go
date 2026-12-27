import { type SVGProps } from 'react'
import { Root as Radio, Item } from '@radix-ui/react-radio-group'
import { themePresets, type ThemePreset } from '@/config/theme-presets'
import { msg } from '@/i18n/msg'
import { CircleCheck, Palette, RotateCcw } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { IconLayoutCompact } from '@/assets/custom/icon-layout-compact'
import { IconLayoutDefault } from '@/assets/custom/icon-layout-default'
import { IconLayoutFull } from '@/assets/custom/icon-layout-full'
import { IconSidebarFloating } from '@/assets/custom/icon-sidebar-floating'
import { IconSidebarInset } from '@/assets/custom/icon-sidebar-inset'
import { IconSidebarSidebar } from '@/assets/custom/icon-sidebar-sidebar'
import { IconThemeDark } from '@/assets/custom/icon-theme-dark'
import { IconThemeLight } from '@/assets/custom/icon-theme-light'
import { IconThemeSystem } from '@/assets/custom/icon-theme-system'
import { cn } from '@/lib/utils'
import { type Collapsible, useLayout } from '@/context/layout-provider'
import { useThemePreset } from '@/context/theme-preset-provider'
import { useTheme } from '@/context/theme-provider'
import { Button } from '@/components/ui/button'
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
  SheetTrigger,
} from '@/components/ui/sheet'
import { useSidebar } from './ui/sidebar'

export function ConfigDrawer() {
  const { t } = useTranslation()
  const { setOpen } = useSidebar()
  const { resetTheme } = useTheme()
  const { resetPreset } = useThemePreset()
  const { resetLayout } = useLayout()

  const handleReset = () => {
    setOpen(true)
    resetTheme()
    resetPreset()
    resetLayout()
  }

  return (
    <Sheet>
      <SheetTrigger asChild>
        <Button
          size='icon'
          variant='ghost'
          aria-label={t('Open theme settings')}
          title={t('Theme Settings')}
          className='size-8 rounded-control text-muted-foreground hover:bg-surface-hover hover:text-foreground'
        >
          <Palette className='size-4' aria-hidden='true' />
        </Button>
      </SheetTrigger>
      <SheetContent className='flex flex-col'>
        <SheetHeader className='pb-0 text-start'>
          <SheetTitle>{t('Theme Settings')}</SheetTitle>
          <SheetDescription>
            {t('Adjust the appearance and layout to suit your preferences.')}
          </SheetDescription>
        </SheetHeader>
        <div className='space-y-6 overflow-y-auto px-4'>
          <ThemeConfig />
          <PresetConfig />
          <SidebarConfig />
          <LayoutConfig />
        </div>
        <SheetFooter className='gap-2'>
          <Button
            variant='destructive'
            onClick={handleReset}
            aria-label={t('Reset all settings to default values')}
          >
            {t('Reset')}
          </Button>
        </SheetFooter>
      </SheetContent>
    </Sheet>
  )
}

function SectionTitle({
  title,
  showReset = false,
  onReset,
  resetAriaLabel,
  className,
}: {
  title: string
  showReset?: boolean
  onReset?: () => void
  /** Shown on the small per-section reset (RotateCcw) for accessibility and tests. */
  resetAriaLabel?: string
  className?: string
}) {
  return (
    <div
      className={cn(
        'mb-2 flex items-center gap-2 text-sm font-semibold text-muted-foreground',
        className
      )}
    >
      {title}
      {showReset && onReset && (
        <Button
          type='button'
          size='icon'
          variant='secondary'
          className='size-5 rounded-control'
          onClick={onReset}
          aria-label={resetAriaLabel}
        >
          <RotateCcw className='size-3' />
        </Button>
      )}
    </div>
  )
}

function RadioGroupItem({
  item,
  isTheme = false,
}: {
  item: {
    value: string
    label: string
    icon: (props: SVGProps<SVGSVGElement>) => React.ReactElement
  }
  isTheme?: boolean
}) {
  const { t } = useTranslation()
  const label = t(item.label)
  return (
    <Item
      value={item.value}
      className={cn('group outline-none', 'transition duration-200 ease-in')}
      aria-label={t('Select {{option}}', { option: label })}
      aria-describedby={`${item.value}-description`}
    >
      <div
        className={cn(
          'relative rounded-control border border-border',
          'group-data-[state=checked]:border-primary group-data-[state=checked]:shadow-pane',
          'group-focus-visible:border-focus-border group-focus-visible:ring-2 group-focus-visible:ring-focus-ring'
        )}
        role='img'
        aria-hidden='false'
        aria-label={t('{{option}} option preview', { option: label })}
      >
        <CircleCheck
          className={cn(
            'size-6 fill-primary stroke-primary-foreground',
            'group-data-[state=unchecked]:hidden',
            'absolute top-0 right-0 translate-x-1/2 -translate-y-1/2'
          )}
          aria-hidden='true'
        />
        <item.icon
          className={cn(
            !isTheme &&
              'fill-primary stroke-primary group-data-[state=unchecked]:fill-muted-foreground group-data-[state=unchecked]:stroke-muted-foreground'
          )}
          aria-hidden='true'
        />
      </div>
      <div
        className='mt-1 text-xs'
        id={`${item.value}-description`}
        aria-live='polite'
      >
        {label}
      </div>
    </Item>
  )
}

function ThemeConfig() {
  const { t } = useTranslation()
  const { defaultTheme, theme, setTheme } = useTheme()
  return (
    <div>
      <SectionTitle
        title={t('Theme')}
        showReset={theme !== defaultTheme}
        onReset={() => setTheme(defaultTheme)}
        resetAriaLabel={t('Reset theme preference to default')}
      />
      <Radio
        value={theme}
        onValueChange={setTheme}
        className='grid w-full max-w-md grid-cols-3 gap-4'
        aria-label={t('Select theme preference')}
        aria-describedby='theme-description'
      >
        {[
          {
            value: 'system',
            label: msg('System'),
            icon: IconThemeSystem,
          },
          {
            value: 'light',
            label: msg('Light'),
            icon: IconThemeLight,
          },
          {
            value: 'dark',
            label: msg('Dark'),
            icon: IconThemeDark,
          },
        ].map((item) => (
          <RadioGroupItem key={item.value} item={item} isTheme />
        ))}
      </Radio>
      <div id='theme-description' className='sr-only'>
        {t('Choose between system preference, light mode, or dark mode')}
      </div>
    </div>
  )
}

function PresetConfig() {
  const { t } = useTranslation()
  const { defaultPreset, preset, setPreset } = useThemePreset()
  return (
    <div>
      <SectionTitle
        title={t('Color preset')}
        showReset={preset !== defaultPreset}
        onReset={() => setPreset(defaultPreset)}
        resetAriaLabel={t('Reset color preset to default')}
      />
      <Radio
        value={preset}
        onValueChange={(v) => setPreset(v as ThemePreset)}
        className='grid w-full max-w-md grid-cols-3 gap-4'
        aria-label={t('Select color preset')}
      >
        {themePresets.map((item) => {
          const label = t(item.label)
          return (
            <Item
              key={item.value}
              value={item.value}
              className='group flex flex-col items-stretch outline-none'
              aria-label={t('Select {{option}}', { option: label })}
            >
              <div
                className={cn(
                  'relative h-12 rounded-control border border-border transition',
                  'group-data-[state=checked]:border-primary group-data-[state=checked]:shadow-pane',
                  'group-hover:border-primary/60 group-focus-visible:border-focus-border group-focus-visible:ring-2 group-focus-visible:ring-focus-ring'
                )}
              >
                <div
                  aria-hidden='true'
                  className='absolute inset-0 rounded-control'
                  style={{
                    background: `linear-gradient(135deg, ${item.swatches[0]} 0%, ${item.swatches[1]} 100%)`,
                  }}
                />
                <CircleCheck
                  className={cn(
                    'absolute top-0 right-0 z-10 size-5 translate-x-1/2 -translate-y-1/2 fill-primary stroke-primary-foreground',
                    'group-data-[state=unchecked]:hidden'
                  )}
                  aria-hidden='true'
                />
              </div>
              <div className='mt-1 truncate text-center text-xs'>{label}</div>
            </Item>
          )
        })}
      </Radio>
    </div>
  )
}

function SidebarConfig() {
  const { t } = useTranslation()
  const { defaultVariant, variant, setVariant } = useLayout()
  return (
    <div className='max-md:hidden'>
      <SectionTitle
        title={t('Sidebar')}
        showReset={defaultVariant !== variant}
        onReset={() => setVariant(defaultVariant)}
        resetAriaLabel={t('Reset sidebar style to default')}
      />
      <Radio
        value={variant}
        onValueChange={setVariant}
        className='grid w-full max-w-md grid-cols-3 gap-4'
        aria-label={t('Select sidebar style')}
        aria-describedby='sidebar-description'
      >
        {[
          {
            value: 'inset',
            label: msg('Inset'),
            icon: IconSidebarInset,
          },
          {
            value: 'floating',
            label: msg('Floating'),
            icon: IconSidebarFloating,
          },
          {
            value: 'sidebar',
            label: msg('Sidebar'),
            icon: IconSidebarSidebar,
          },
        ].map((item) => (
          <RadioGroupItem key={item.value} item={item} />
        ))}
      </Radio>
      <div id='sidebar-description' className='sr-only'>
        {t('Choose between inset, floating, or standard sidebar layout')}
      </div>
    </div>
  )
}

function LayoutConfig() {
  const { t } = useTranslation()
  const { open, setOpen } = useSidebar()
  const { defaultCollapsible, collapsible, setCollapsible } = useLayout()

  const radioState = open ? 'default' : collapsible

  return (
    <div className='max-md:hidden'>
      <SectionTitle
        title={t('Layout')}
        showReset={radioState !== 'default'}
        onReset={() => {
          setOpen(true)
          setCollapsible(defaultCollapsible)
        }}
        resetAriaLabel={t('Reset layout options to default')}
      />
      <Radio
        value={radioState}
        onValueChange={(v) => {
          if (v === 'default') {
            setOpen(true)
            return
          }
          setOpen(false)
          setCollapsible(v as Collapsible)
        }}
        className='grid w-full max-w-md grid-cols-3 gap-4'
        aria-label={t('Select layout style')}
        aria-describedby='layout-description'
      >
        {[
          {
            value: 'default',
            label: msg('Default'),
            icon: IconLayoutDefault,
          },
          {
            value: 'icon',
            label: msg('Compact'),
            icon: IconLayoutCompact,
          },
          {
            value: 'offcanvas',
            label: msg('Full layout'),
            icon: IconLayoutFull,
          },
        ].map((item) => (
          <RadioGroupItem key={item.value} item={item} />
        ))}
      </Radio>
      <div id='layout-description' className='sr-only'>
        {t(
          'Choose between default expanded, compact icon-only, or full layout mode'
        )}
      </div>
    </div>
  )
}
