type Dict = Record<string, string>
type Summary = {
  base: string
  locales: Record<
    string,
    { file: string; keys: number; extrasCount: number; untranslatedCount: number }
  >
}
export declare function baseKey(key: string): string
export declare function sync(input: {
  sources: Record<string, string>
  locales: Record<string, Dict>
  extras?: Record<string, Dict>
}): {
  locales: Record<string, Dict>
  extras: Record<string, Dict>
  reports: { untranslated: Record<string, Dict>; summary: Summary }
}
export declare function stringify(value: unknown): string
export declare function localeFile(dict: Dict): string
