export type Language = 'en' | 'zh-CN';

export const LANGUAGES: Language[] = ['en', 'zh-CN'];

export const LANGUAGE_STORAGE_KEY = 'k8s_access_language';

export function isLanguage(value: unknown): value is Language {
  return value === 'en' || value === 'zh-CN';
}

/** Pick the UI language: a saved choice first, then the browser language. */
export function resolveLanguage(
  stored: string | null | undefined,
  browser: string | undefined,
): Language {
  if (isLanguage(stored)) return stored;
  if (browser && browser.toLowerCase().startsWith('zh')) return 'zh-CN';
  return 'en';
}
