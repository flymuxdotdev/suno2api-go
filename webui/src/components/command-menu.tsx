import React from 'react'
import { useNavigate } from '@tanstack/react-router'
import { ArrowRight, ChevronRight, Laptop } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useSearch } from '@/context/search-provider'
import { useTheme } from '@/context/theme-provider'
import {
  CommandDialog,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
  CommandSeparator,
} from '@/components/ui/command'
import { MoonIcon, SunIcon } from '@/components/nav-icons'
import { useNavGroups } from './layout/nav-filter'
import { ScrollArea } from './ui/scroll-area'

export function CommandMenu() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const { setTheme } = useTheme()
  const { open, setOpen } = useSearch()
  const navGroups = useNavGroups()

  const runCommand = React.useCallback(
    (command: () => unknown) => {
      setOpen(false)
      command()
    },
    [setOpen]
  )

  return (
    <CommandDialog modal open={open} onOpenChange={setOpen}>
      <CommandInput placeholder={t('Type a command or search...')} />
      <CommandList>
        <ScrollArea type='hover' className='h-72 pe-1'>
          <CommandEmpty>{t('No results found.')}</CommandEmpty>
          {navGroups.map((group, i) => (
            <CommandGroup
              key={group.title ?? i}
              heading={group.title && t(group.title)}
            >
              {group.items.map((navItem, idx) => {
                const Icon = navItem.icon
                if (navItem.url)
                  return (
                    <CommandItem
                      key={`${navItem.url}-${idx}`}
                      value={t(navItem.title)}
                      onSelect={() => {
                        runCommand(() => navigate({ to: navItem.url }))
                      }}
                    >
                      {Icon ? (
                        <Icon className='size-4 text-muted-foreground' />
                      ) : (
                        <div className='flex size-4 items-center justify-center'>
                          <ArrowRight className='size-2 text-muted-foreground/80' />
                        </div>
                      )}
                      {t(navItem.title)}
                    </CommandItem>
                  )

                return navItem.items?.map((subItem, subIdx) => {
                  const SubIcon = subItem.icon
                  return (
                    <CommandItem
                      key={`${navItem.title}-${subItem.url}-${subIdx}`}
                      value={`${t(navItem.title)}-${t(subItem.title)}-${subItem.url}`}
                      onSelect={() => {
                        runCommand(() => navigate({ to: subItem.url }))
                      }}
                    >
                      {SubIcon ? (
                        <SubIcon className='size-4 text-muted-foreground' />
                      ) : (
                        <div className='flex size-4 items-center justify-center'>
                          <ArrowRight className='size-2 text-muted-foreground/80' />
                        </div>
                      )}
                      {t(navItem.title)} <ChevronRight /> {t(subItem.title)}
                    </CommandItem>
                  )
                })
              })}
            </CommandGroup>
          ))}
          <CommandSeparator />
          <CommandGroup heading={t('Theme')}>
            <CommandItem onSelect={() => runCommand(() => setTheme('light'))}>
              <SunIcon className='size-4 text-muted-foreground' />
              <span>{t('Light')}</span>
            </CommandItem>
            <CommandItem onSelect={() => runCommand(() => setTheme('dark'))}>
              <MoonIcon className='size-4 text-muted-foreground' />
              <span>{t('Dark')}</span>
            </CommandItem>
            <CommandItem onSelect={() => runCommand(() => setTheme('system'))}>
              <Laptop className='size-4 text-muted-foreground' />
              <span>{t('System')}</span>
            </CommandItem>
          </CommandGroup>
        </ScrollArea>
      </CommandList>
    </CommandDialog>
  )
}
