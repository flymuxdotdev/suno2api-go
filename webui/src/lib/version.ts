export function formatAppVersion(version: string): string {
  const cleaned = version.trim().replace(/^v+/i, '')
  if (!cleaned) return ''
  return /^\d/.test(cleaned) ? `v${cleaned}` : cleaned
}
