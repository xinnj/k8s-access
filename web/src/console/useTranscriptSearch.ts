import { useCallback, useMemo, useState } from 'react';
import { countOccurrences } from './highlight';

export interface SearchItem {
  kind: 'message' | 'output';
  id: string;
  text: string;
}

/** One occurrence of the query: the item it is in and its index within that item. */
export interface SearchMatch {
  itemId: string;
  occurrence: number;
}

export interface SearchState {
  query: string;
  setQuery: (query: string) => void;
  /** Every occurrence, in transcript order, so next/previous walk individual matches. */
  matches: SearchMatch[];
  current: number;
  currentMatch: SearchMatch | null;
  next: () => void;
  previous: () => void;
  isOpen: boolean;
  open: () => void;
  close: () => void;
}

/**
 * Every occurrence of the query, item by item, in the order the transcript shows them.
 * One card with five hits contributes five matches, not one.
 */
export function findMatches(items: SearchItem[], query: string): SearchMatch[] {
  const needle = query.trim();
  if (needle === '') return [];
  const matches: SearchMatch[] = [];
  for (const item of items) {
    const total = countOccurrences(item.text, needle);
    for (let occurrence = 0; occurrence < total; occurrence += 1) {
      matches.push({ itemId: item.id, occurrence });
    }
  }
  return matches;
}

/**
 * Plain-text, case-insensitive search over the open conversation. No regex in v1: a
 * half-typed regex throws on every keystroke and the transcript is not a code editor.
 */
export function useTranscriptSearch(items: SearchItem[]): SearchState {
  const [query, setQueryRaw] = useState('');
  const [index, setIndex] = useState(0);
  const [isOpen, setIsOpen] = useState(false);

  const matches = useMemo(() => findMatches(items, query), [items, query]);

  const setQuery = useCallback((value: string) => {
    setQueryRaw(value);
    setIndex(0);
  }, []);

  // The transcript can shrink while the query stays; keep the cursor in range.
  const current = index < matches.length ? index : 0;

  const next = useCallback(() => {
    setIndex((value) => (matches.length === 0 ? 0 : (value + 1) % matches.length));
  }, [matches.length]);

  const previous = useCallback(() => {
    setIndex((value) =>
      matches.length === 0 ? 0 : (value - 1 + matches.length) % matches.length,
    );
  }, [matches.length]);

  return {
    query,
    setQuery,
    matches,
    current,
    currentMatch: matches[current] ?? null,
    next,
    previous,
    isOpen,
    open: useCallback(() => setIsOpen(true), []),
    close: useCallback(() => {
      setIsOpen(false);
      setQueryRaw('');
      setIndex(0);
    }, []),
  };
}
