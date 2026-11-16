import { Quote, Sparkles } from 'lucide-react'
import { motion, useReducedMotion } from 'motion/react'
import { useTranslation } from 'react-i18next'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'

// Sample figures for the redemption card. They illustrate what the console's
// redemption view looks like; edit the plan names here when the lineup
// changes.
const PLAN_REDEMPTION = [
  { service: 'ChatGPT Plus', share: 41 },
  { service: 'Claude Pro', share: 31 },
  { service: 'Gemini Advanced', share: 16 },
  { service: 'Codex Max', share: 12 },
] as const

const EASE_OUT = [0.22, 1, 0.36, 1] as const

/**
 * Brand panel beside the auth forms: a tinted gradient with a redemption
 * card and a customer quote. Colors come from the theme tokens, so it
 * follows the active preset in both light and dark mode.
 */
export function AuthShowcase() {
  const { t } = useTranslation()
  const reduceMotion = useReducedMotion()

  return (
    <div
      data-slot='auth-showcase'
      className='relative flex h-full flex-col justify-between overflow-hidden rounded-[28px] bg-[linear-gradient(180deg,color-mix(in_oklab,var(--primary)_16%,var(--background))_0%,color-mix(in_oklab,var(--primary)_5%,var(--background))_55%,color-mix(in_oklab,var(--chart-3)_18%,var(--background))_100%)] p-10 xl:p-14'
    >
      <div
        aria-hidden='true'
        className='pointer-events-none absolute inset-0 bg-[linear-gradient(color-mix(in_oklab,var(--primary)_9%,transparent)_1px,transparent_1px),linear-gradient(90deg,color-mix(in_oklab,var(--primary)_9%,transparent)_1px,transparent_1px)] [mask-image:radial-gradient(ellipse_80%_60%_at_50%_30%,black_30%,transparent_100%)] bg-[size:48px_48px] opacity-70'
      />
      <div
        aria-hidden='true'
        className='pointer-events-none absolute -top-24 -right-24 size-96 rounded-full bg-primary/25 blur-[100px]'
      />

      <div className='relative flex flex-col gap-3'>
        <span className='text-[13px] font-semibold tracking-[0.12em] text-primary uppercase'>
          {t('Subscription studio')}
        </span>
        <h2 className='max-w-[440px] text-[34px] leading-[1.08] font-semibold tracking-[-0.04em] text-balance break-keep text-foreground xl:text-[40px]'>
          {t('Every AI subscription, one workbench.')}
        </h2>
      </div>

      <motion.div
        initial={reduceMotion ? false : { opacity: 0, y: 24 }}
        animate={{ opacity: 1, y: 0 }}
        transition={{ duration: 0.7, delay: 0.2, ease: EASE_OUT }}
        className='relative my-10 [@media(max-height:820px)]:my-6'
      >
        <Card className='max-w-[460px] gap-4 rounded-2xl border border-white py-6 text-base shadow-[0_30px_80px_-30px_color-mix(in_oklab,var(--primary)_45%,transparent)] ring-0 dark:border-border'>
          <CardHeader className='px-6'>
            <CardTitle className='flex items-center gap-2 text-sm font-semibold text-primary'>
              <Sparkles className='size-4' aria-hidden='true' />
              {t('Redemptions · this week')}
            </CardTitle>
          </CardHeader>
          <CardContent className='flex flex-col gap-4 px-6'>
            <p className='text-sm leading-[22px] text-muted-foreground'>
              <span className='rounded bg-primary/15 px-1 font-medium text-foreground'>
                {PLAN_REDEMPTION[0].service}
              </span>{' '}
              {t('is the most redeemed plan this week, up 38% from last week.')}
            </p>

            <ul className='flex flex-col gap-2.5'>
              {PLAN_REDEMPTION.map((item, index) => (
                <li key={item.service}>
                  <div className='mb-1 flex items-center justify-between gap-3 text-xs text-muted-foreground'>
                    <span className='min-w-0 truncate font-mono'>
                      {item.service}
                    </span>
                    <span className='font-semibold text-foreground'>
                      {item.share}%
                    </span>
                  </div>
                  <div className='h-1.5 overflow-hidden rounded-full bg-muted'>
                    <motion.div
                      className='h-full rounded-full bg-primary'
                      initial={reduceMotion ? false : { width: 0 }}
                      animate={{ width: `${item.share}%` }}
                      transition={{
                        delay: 0.6 + index * 0.15,
                        duration: 0.9,
                        ease: 'easeOut',
                      }}
                    />
                  </div>
                </li>
              ))}
            </ul>
          </CardContent>
        </Card>
      </motion.div>

      {/* Short screens drop the quote so the card is never clipped. */}
      <figure className='relative flex max-w-[460px] flex-col gap-4 [@media(max-height:760px)]:hidden'>
        <Quote
          className='size-6 fill-current text-primary opacity-80'
          aria-hidden='true'
        />
        <blockquote className='text-[17px] leading-[27px] text-foreground'>
          {t(
            'We used to keep our AI accounts in a spreadsheet and a shared inbox. Now stock, redemption and renewal live in one console.'
          )}
        </blockquote>
        <figcaption className='flex items-center gap-3'>
          <span
            aria-hidden='true'
            className='flex size-9 items-center justify-center rounded-full bg-primary/15 text-sm font-semibold text-primary'
          >
            {t('Mira').charAt(0)}
          </span>
          <span className='flex flex-col'>
            <span className='text-sm font-semibold text-foreground'>
              {t('Mira')}
            </span>
            <span className='text-[13px] text-muted-foreground'>
              {t('AI operations lead')}
            </span>
          </span>
        </figcaption>
      </figure>
    </div>
  )
}
