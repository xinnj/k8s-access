import { useCallback, useMemo, useState } from 'react';

export interface SearchItem {
  kind: 'message' | 'output';
  id: string;
  text: string;
}

interface SearchState {
  query: string;
  setQuery: (query: string) => void;
  /** Ordered matching item ids, so next/previous can walk the transcript. */
  hits: string[];
  current: number;
  next: () => void;
  previous: () => void;
  isOpen: boolean;
  open: () => void;
  close: () => void;
}

/** Returns every item whose text contains the query, in transcript order. */
export function findHits(items: SearchItem[], query: string): string[] {
  const needle = query.trim().toLowerCase();
  if (needle === '') return [];
  return items.filter((item) => item.text.toLowerCase().includes(needle)).map((item) => item.id);
}

/**
 * Plain-text, case-insensitive search over the open conversation. No regex in v1: a
 * half-typed regex throws on every keystroke and the transcript is not a code editor.
 */
export function useTranscriptSearch(items: SearchItem[]): SearchState {
  const [query, setQueryRaw] = useState('');
  const [index, setIndex] = useState(0);
  const [isOpen, setIsOpen] = useState(false);

  const hits = useMemo(() => findHits(items, query), [items, query]);

  const setQuery = useCallback((value: string) => {
    setQueryRaw(value);
    setIndex(0);
  }, []);

  const next = useCallback(() => {
    setIndex((current) => (hits.length === 0 ? 0 : (current + 1) % hits.length));
  }, [hits.length]);

  const previous = useCallback(() => {
    setIndex((current) =>
      hits.length === 0 ? 0 : (current - 1 + hits.length) % hits.length,
    );
  }, [hits.length]);

  return {
    query,
    setQuery,
    hits,
    current: index,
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
