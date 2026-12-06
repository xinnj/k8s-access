/** One piece of text; `occurrence` is the hit's index within the whole search item. */
export interface TextPart {
  text: string;
  hit: boolean;
  occurrence: number;
}

/** Counts non-overlapping, case-insensitive occurrences, like a browser's find bar. */
export function countOccurrences(text: string, term: string): number {
  const needle = term.toLowerCase();
  if (needle === '') return 0;
  const haystack = text.toLowerCase();
  let count = 0;
  let at = haystack.indexOf(needle);
  while (at !== -1) {
    count += 1;
    at = haystack.indexOf(needle, at + needle.length);
  }
  return count;
}

/**
 * Splits text into plain runs and hits. `firstOccurrence` is the index of the first hit in
 * this text within the whole item, so a command line and its output number as one run.
 */
export function splitMatches(
  text: string,
  term: string,
  firstOccurrence = 0,
): TextPart[] {
  const needle = term.toLowerCase();
  if (needle === '') return [{ text, hit: false, occurrence: -1 }];
  const haystack = text.toLowerCase();
  const parts: TextPart[] = [];
  let occurrence = firstOccurrence;
  let start = 0;
  let at = haystack.indexOf(needle);
  while (at !== -1) {
    if (at > start) parts.push({ text: text.slice(start, at), hit: false, occurrence: -1 });
    parts.push({ text: text.slice(at, at + needle.length), hit: true, occurrence });
    occurrence += 1;
    start = at + needle.length;
    at = haystack.indexOf(needle, start);
  }
  if (start < text.length) {
    parts.push({ text: text.slice(start), hit: false, occurrence: -1 });
  }
  return parts;
}
