/**
 * Marks a string literal in static data (nav items, select options, ...) as
 * an i18n key. It returns the key unchanged; the consumer translates it at
 * render time with `t(key)`, so a language switch re-renders correctly.
 *
 * Use it instead of a bare string so `locales.test.ts` can check the key
 * exists in every locale, the same way it checks literal t() calls.
 */
export const msg = <T extends string>(key: T): T => key
