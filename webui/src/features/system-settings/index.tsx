import { useRef, useState, type KeyboardEvent } from 'react'
import { useQuery } from '@tanstack/react-query'
import { getSystemSettingsOptions } from '@/client/@tanstack/react-query.gen'
import {
  ArrowLeftRight,
  HardDrive,
  KeyRound,
  Lock,
  Mail,
  Mic,
  Shield,
  ShieldCheck,
  SlidersHorizontal,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useCan } from '@/lib/session'
import { cn } from '@/lib/utils'
import { AppHeader } from '@/components/layout/app-header'
import { SectionPage } from '@/components/layout/section-page'
import { TitledCard } from '@/components/titled-card'
import { AdminApiKeysSection } from './admin-api-keys-section'
import { AuthSettingsForm } from './auth-settings-form'
import { CaptchaSettingsForm } from './captcha-settings-form'
import { MailSettingsForm } from './mail-settings-form'
import { ObjectStorageSettingsForm } from './object-storage-settings-form'
import { OidcSettingsForm } from './oidc-settings-form'
import { SunoModelMappingSettingsForm } from './suno-model-mapping-settings-form'
import { SunoTuningSettingsForm } from './suno-tuning-settings-form'
import { VoiceSettingsForm } from './voice-settings-form'

type SettingsSection =
  | 'auth'
  | 'mail'
  | 'captcha'
  | 'storage'
  | 'voice'
  | 'tuning'
  | 'security'

const SECTION_KEYS: SettingsSection[] = [
  'auth',
  'mail',
  'captcha',
  'storage',
  'voice',
  'tuning',
  'security',
]

/**
 * System Settings with a quiet underline tab bar: full content width for
 * forms, clear visual separation per domain, and zero nested sidebar clutter.
 */
export function SystemSettings() {
  const { t } = useTranslation()
  const can = useCan()
  const settings = useQuery(getSystemSettingsOptions())
  const data = settings.data
  const [section, setSection] = useState<SettingsSection>('auth')
  const tabRefs = useRef<
    Partial<Record<SettingsSection, HTMLButtonElement | null>>
  >({})

  const tabs: {
    key: SettingsSection
    label: string
    icon: React.ReactNode
    activeDot?: boolean
  }[] = [
    {
      key: 'auth',
      label: t('Auth & SSO'),
      icon: <Shield className='size-3.5' />,
      activeDot: data?.oidc?.enabled,
    },
    {
      key: 'mail',
      label: t('Mail (SMTP)'),
      icon: <Mail className='size-3.5' />,
      activeDot: data?.mail?.enabled,
    },
    {
      key: 'captcha',
      label: t('Captcha solver'),
      icon: <ShieldCheck className='size-3.5' />,
      activeDot: data?.captcha?.enabled,
    },
    {
      key: 'storage',
      label: t('Object storage'),
      icon: <HardDrive className='size-3.5' />,
      activeDot: Boolean(
        data?.objectStorage?.enabled || data?.objectStorage?.effectiveProvider
      ),
    },
    {
      key: 'voice',
      label: t('Voice cloning'),
      icon: <Mic className='size-3.5' />,
      activeDot: data?.voice?.enabled,
    },
    {
      key: 'tuning',
      label: t('Gateway settings'),
      icon: <SlidersHorizontal className='size-3.5' />,
    },
    {
      key: 'security',
      label: t('Security'),
      icon: <Lock className='size-3.5' />,
    },
  ]

  function handleTabKeyDown(event: KeyboardEvent<HTMLButtonElement>) {
    const idx = SECTION_KEYS.indexOf(section)
    let next = -1
    if (event.key === 'ArrowRight') next = (idx + 1) % SECTION_KEYS.length
    else if (event.key === 'ArrowLeft')
      next = (idx - 1 + SECTION_KEYS.length) % SECTION_KEYS.length
    else if (event.key === 'Home') next = 0
    else if (event.key === 'End') next = SECTION_KEYS.length - 1
    if (next < 0) return
    event.preventDefault()
    const nextKey = SECTION_KEYS[next]
    setSection(nextKey)
    tabRefs.current[nextKey]?.focus()
  }

  return (
    <>
      <AppHeader fixed />

      <SectionPage title={t('System Settings')}>
        <div className='flex flex-col gap-6'>
          <div className='border-b border-border'>
            <div
              role='tablist'
              aria-label={t('System Settings')}
              className='-mb-px flex items-stretch gap-1 overflow-x-auto [scrollbar-width:none] [&::-webkit-scrollbar]:hidden'
            >
              {tabs.map((tab) => {
                const selected = section === tab.key
                return (
                  <button
                    key={tab.key}
                    ref={(el) => {
                      tabRefs.current[tab.key] = el
                    }}
                    id={`settings-tab-${tab.key}`}
                    type='button'
                    role='tab'
                    aria-selected={selected}
                    aria-controls={`settings-panel-${tab.key}`}
                    tabIndex={selected ? 0 : -1}
                    onClick={() => setSection(tab.key)}
                    onKeyDown={handleTabKeyDown}
                    className={cn(
                      'relative inline-flex shrink-0 cursor-pointer items-center gap-2 rounded-t-md px-3 pt-2 pb-2.5 text-[13px] whitespace-nowrap transition-colors focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-ring',
                      'after:absolute after:inset-x-2.5 after:bottom-0 after:h-0.5 after:rounded-full after:transition-colors',
                      selected
                        ? 'font-semibold text-foreground after:bg-foreground'
                        : 'font-medium text-muted-foreground after:bg-transparent hover:bg-muted/50 hover:text-foreground'
                    )}
                  >
                    {tab.icon}
                    <span>{tab.label}</span>
                    {tab.activeDot !== undefined && (
                      <span
                        className={cn(
                          'size-1.5 shrink-0 rounded-full',
                          tab.activeDot
                            ? 'bg-emerald-500'
                            : 'bg-muted-foreground/30'
                        )}
                      />
                    )}
                  </button>
                )
              })}
            </div>
          </div>

          <div
            role='tabpanel'
            id={`settings-panel-${section}`}
            aria-labelledby={`settings-tab-${section}`}
            className='space-y-6'
          >
            {section === 'security' ? (
              <AdminApiKeysSection />
            ) : data ? (
              <>
                {section === 'auth' && (
                  <>
                    <TitledCard
                      icon={<Shield />}
                      title={t('Registration and sign-in')}
                      description={t(
                        'Who can create an account, how they sign in, and site-wide link defaults.'
                      )}
                    >
                      <AuthSettingsForm
                        settings={data.auth}
                        readOnly={!can('setting:update')}
                      />
                    </TitledCard>
                    <TitledCard
                      icon={<KeyRound />}
                      title={t('Single sign-on (OIDC)')}
                      description={t(
                        'Let people sign in with an OpenID Connect identity provider.'
                      )}
                    >
                      <OidcSettingsForm
                        settings={data.oidc}
                        readOnly={!can('setting:update')}
                      />
                    </TitledCard>
                  </>
                )}

                {section === 'mail' && (
                  <TitledCard
                    icon={<Mail />}
                    title={t('Mail (SMTP)')}
                    description={t(
                      'Configure outgoing SMTP email for account verification and password reset.'
                    )}
                  >
                    <MailSettingsForm
                      settings={data.mail}
                      readOnly={!can('setting:update')}
                    />
                  </TitledCard>
                )}

                {section === 'captcha' && (
                  <TitledCard
                    icon={<ShieldCheck />}
                    title={t('Captcha solver')}
                    description={t(
                      'Configure a third-party captcha solving platform for Suno Studio requests.'
                    )}
                  >
                    <CaptchaSettingsForm
                      settings={data.captcha}
                      readOnly={!can('setting:update')}
                    />
                  </TitledCard>
                )}

                {section === 'storage' && (
                  <TitledCard
                    icon={<HardDrive />}
                    title={t('Object storage')}
                    description={t(
                      'Store generated audio and cover art in S3-compatible storage, UCloud US3, or Qiniu Kodo.'
                    )}
                  >
                    <ObjectStorageSettingsForm
                      settings={data.objectStorage}
                      readOnly={!can('setting:update')}
                    />
                  </TitledCard>
                )}

                {section === 'voice' && (
                  <TitledCard
                    icon={<Mic />}
                    title={t('Voice cloning')}
                    description={t(
                      'Configure the voice cloning provider used to rebuild voices when an upstream account becomes unavailable.'
                    )}
                  >
                    <VoiceSettingsForm
                      settings={data.voice}
                      readOnly={!can('setting:update')}
                    />
                  </TitledCard>
                )}

                {section === 'tuning' && (
                  <>
                    <TitledCard
                      icon={<ArrowLeftRight />}
                      title={t('Global model mapping')}
                      description={t(
                        'Rewrite requested model names gateway-wide before group checks and account scheduling. Changes apply live across all replicas.'
                      )}
                    >
                      <SunoModelMappingSettingsForm
                        settings={data.sunoModelMapping}
                        readOnly={!can('setting:update')}
                      />
                    </TitledCard>
                    <TitledCard
                      icon={<SlidersHorizontal />}
                      title={t('Gateway settings')}
                      description={t(
                        'Adjust account failover, cooldown durations, clip pipeline timeouts, and background maintenance intervals. Changes apply live across all replicas.'
                      )}
                    >
                      <SunoTuningSettingsForm
                        settings={data.sunoTuning}
                        readOnly={!can('setting:update')}
                      />
                    </TitledCard>
                  </>
                )}
              </>
            ) : (
              <p className='text-sm text-muted-foreground'>
                {settings.isError
                  ? t('Something went wrong!')
                  : t('Loading...')}
              </p>
            )}
          </div>
        </div>
      </SectionPage>
    </>
  )
}
