import {
  createContext,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from 'react';
import { LANGUAGE_STORAGE_KEY, resolveLanguage, type Language } from './language';
import { catalogs } from './catalog';
import type { Messages } from './messages/en';

interface LanguageValue {
  language: Language;
  setLanguage: (language: Language) => void;
  t: Messages;
}

const LanguageContext = createContext<LanguageValue | null>(null);

function readStoredLanguage(): string | null {
  try {
    return localStorage.getItem(LANGUAGE_STORAGE_KEY);
  } catch {
    return null;
  }
}

export function LanguageProvider({ children }: { children: ReactNode }) {
  const [language, setLanguage] = useState<Language>(() =>
    resolveLanguage(
      readStoredLanguage(),
      typeof navigator === 'undefined' ? undefined : navigator.language,
    ),
  );

  // Save the resolved language too, so pages outside React (the Manage proxy
  // script) can always read it.
  useEffect(() => {
    try {
      localStorage.setItem(LANGUAGE_STORAGE_KEY, language);
    } catch {
      // Private mode may block storage; the choice still lasts for this page.
    }
    document.documentElement.lang = language;
  }, [language]);

  const value = useMemo<LanguageValue>(
    () => ({ language, setLanguage, t: catalogs[language] }),
    [language],
  );

  return <LanguageContext.Provider value={value}>{children}</LanguageContext.Provider>;
}

function useLanguageValue(): LanguageValue {
  const value = useContext(LanguageContext);
  if (!value) throw new Error('useT/useLanguage must be used inside LanguageProvider');
  return value;
}

export function useT(): Messages {
  return useLanguageValue().t;
}

export function useLanguage(): { language: Language; setLanguage: (language: Language) => void } {
  const { language, setLanguage } = useLanguageValue();
  return { language, setLanguage };
}
