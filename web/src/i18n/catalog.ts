import { LANGUAGE_STORAGE_KEY, resolveLanguage, type Language } from './language.ts';
import { en, type Messages } from './messages/en.ts';
import { zhCN } from './messages/zh-CN.ts';

export const catalogs: Record<Language, Messages> = { en, 'zh-CN': zhCN };

export function messagesFor(language: Language): Messages {
  return catalogs[language];
}

/** The messages for the current language, for code outside React (the API client). */
export function currentMessages(): Messages {
  let stored: string | null = null;
  try {
    stored = localStorage.getItem(LANGUAGE_STORAGE_KEY);
  } catch {
    // Storage can be blocked; fall back to the browser language.
  }
  const browser = typeof navigator === 'undefined' ? undefined : navigator.language;
  return catalogs[resolveLanguage(stored, browser)];
}
