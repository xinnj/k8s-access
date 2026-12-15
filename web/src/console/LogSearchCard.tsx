import { useState } from 'react';
import type { LogSearchDTO } from '../api';
import { useLanguage, useT } from '../i18n';
import { countOccurrences } from './highlight';
import MarkedText from './MarkedText';
import OutputBody from './OutputBody';

interface LogSearchCardProps {
  search: LogSearchDTO;
  /** Search forces a matching card open; the toggle collapses it again by hand. */
  forceOpen?: boolean;
  /** The search term to mark inside the summary and output, already trimmed. */
  highlight?: string;
  /** The occurrence to focus, counting the summary's hits before the output's. */
  activeOccurrence?: number | null;
}

/** `1,234 hits`; a truncated result is a lower bound (`≥10,000 hits`). */
/**
 * One log search. It has the command card's expansion behavior without its command
 * affordances: the result was already read by the model, so there is no "Ask the AI
 * about this", and the card says so instead.
 */
export default function LogSearchCard({
  search,
  forceOpen = false,
  highlight = '',
  activeOccurrence = null,
}: LogSearchCardProps) {
  // The shared output body reports when the reader's own Expand needs the card's full
  // width; the card owns the class so its border and header widen with the box.
  const t = useT();
  const { language } = useLanguage();
  const [wide, setWide] = useState(false);
  // A failed search stores 0 rather than an unknown, and a running one has no total
  // yet, so only a finished search's number means anything.
  const hits =
    search.status === 'finished'
      ? t.logSearchCard.hits(
          (search.total_hits ?? 0).toLocaleString(language),
          Boolean(search.truncated),
        )
      : '';
  const running = search.status === 'running';
  const statusClass = running ? 'run' : search.status === 'finished' ? 'done' : 'stopped';
  const borderClass = running ? 'live' : search.status === 'finished' ? 'done' : 'stopped';
  // Hits are numbered summary first, then output, matching the search item's text.
  const term = highlight.trim();
  const summaryHits = countOccurrences(search.summary, term);
  const activeInSummary =
    activeOccurrence !== null && activeOccurrence < summaryHits ? activeOccurrence : null;
  const activeInOutput =
    activeOccurrence !== null && activeOccurrence >= summaryHits
      ? activeOccurrence - summaryHits
      : null;

  return (
    <div className={`cmd log-search cmd-${borderClass}${wide ? ' cmd-wide' : ''}`}>
      <div className="cmd-top">
        <span className="badge ro">{t.logSearchCard.badge}</span>
        <span className={`badge ${statusClass}`}>{(t.assistantCommon.status as Record<string, string>)[search.status] ?? search.status}</span>
        {hits !== '' ? <span className="badge done">{hits}</span> : null}
      </div>
      <div className="cmd-line">
        <MarkedText
          text={search.summary}
          term={term}
          firstOccurrence={0}
          active={activeInSummary}
        />
      </div>
      <OutputBody
        text={search.output}
        forceOpen={forceOpen}
        highlight={term}
        firstOccurrence={summaryHits}
        activeOccurrence={activeInOutput}
        emptyLabel={running ? t.logSearchCard.searching : t.output.noOutput}
        defaultOpen={running}
        leading={<span>{t.logSearchCard.readByAi}</span>}
        onWideChange={setWide}
      />
    </div>
  );
}
