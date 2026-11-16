import { describe, expect, it } from 'vitest'
import { avatarColor, avatarInitial } from './avatar'

describe('avatarColor', () => {
  it('is stable per name and differs between names', () => {
    expect(avatarColor('Ada')).toEqual(avatarColor('Ada'))
    expect(avatarColor('Ada').backgroundColor).not.toBe(
      avatarColor('Grace').backgroundColor
    )
  })

  it('uses white text on an hsl background', () => {
    const { backgroundColor, color } = avatarColor('张三')
    expect(backgroundColor).toMatch(/^hsl\(\d+ 55% 45%\)$/)
    expect(color).toBe('#fff')
  })
})

describe('avatarInitial', () => {
  it('takes the first character, uppercased', () => {
    expect(avatarInitial('ada lovelace')).toBe('A')
    expect(avatarInitial('  grace')).toBe('G')
  })

  it('handles CJK and astral characters', () => {
    expect(avatarInitial('张三')).toBe('张')
    expect(avatarInitial('😀 smile')).toBe('😀')
  })

  it('falls back to ? for an empty name', () => {
    expect(avatarInitial('   ')).toBe('?')
  })
})
