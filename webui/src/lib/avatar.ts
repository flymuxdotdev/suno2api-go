import type { CSSProperties } from 'react'

/**
 * A stable color per name for avatar fallbacks, so people are easy to tell
 * apart at a glance. Lightness is kept low enough for white text.
 */
export function avatarColor(
  name: string
): Pick<CSSProperties, 'backgroundColor' | 'color'> {
  let hash = 0
  for (const char of name) {
    hash = (Math.imul(hash, 31) + (char.codePointAt(0) ?? 0)) >>> 0
  }
  return { backgroundColor: `hsl(${hash % 360} 55% 45%)`, color: '#fff' }
}

/** First character of the name (works for CJK names too), uppercased. */
export function avatarInitial(name: string): string {
  const [first] = Array.from(name.trim())
  return first ? first.toUpperCase() : '?'
}
