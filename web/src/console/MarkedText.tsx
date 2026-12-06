import type { ReactNode } from 'react';
import { splitMatches } from './highlight';

interface MarkedTextProps {
  text: string;
  term: string;
  /** Index of this text's first hit within the whole search item. */
  firstOccurrence?: number;
  /** The hit that arrows and Enter should focus, or null. */
  active?: number | null;
}

/** Renders text with its hits marked; the active hit gets its own class so it can be
 * scrolled into view and styled. */
export default function MarkedText({
  text,
  term,
  firstOccurrence = 0,
  active = null,
}: MarkedTextProps): ReactNode {
  return (
    <>
      {splitMatches(text, term, firstOccurrence).map((part, index) =>
        part.hit ? (
          <mark
            key={index}
            className={`search-hit${part.occurrence === active ? ' search-current' : ''}`}
          >
            {part.text}
          </mark>
        ) : (
          <span key={index}>{part.text}</span>
        ),
      )}
    </>
  );
}
