import { msg } from '@/i18n/msg'

/**
 * Official managed /v0 cloud upstream offered in the WebUI
 * quick-start and API Key upstream flows.
 */
export const OFFICIAL_CLOUD_FALLBACK = {
  name: 'HUM Music Cloud',
  baseUrl: 'https://api.humdock.com',
  registerUrl: 'https://www.humdock.com/developer?ref=suno2api-webui',
} as const

export type ProxySponsor = {
  id: string
  name: string
  /** Translation key (wrapped with msg(...)) rendered as short description. */
  tagline: string
  url: string
}

/**
 * Sponsored residential / ISP proxy recommendations shown unobtrusively
 * inside the proxy creation forms. Add items here to publish active sponsors.
 */
export const PROXY_SPONSORS: ProxySponsor[] = []

/**
 * Minimal partner inquiry link shown when PROXY_SPONSORS is empty.
 */
export const PROXY_SPONSOR_INQUIRY = {
  url: 'https://suno2api.com/sponsor?slot=proxy&ref=suno2api-webui',
  label: msg('Proxy provider? Partner with us'),
} as const
