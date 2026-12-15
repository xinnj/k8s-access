import { useState } from 'react';
import { useT } from '../i18n';
import Markdown from './MarkdownView';
import type { SearchMatch } from './useTranscriptSearch';
import type { TraceStep } from './transcriptModel';

interface TraceStepsProps {
  steps: TraceStep[];
  /** True while this turn is still running: the trace opens by itself. */
  running: boolean;
  /** Lower-case search text; a hit opens the trace even after the turn ended. */
  query?: string;
  activeMatch?: SearchMatch | null;
}

/**
 * One quiet line for the work a turn did: "2 steps". While the turn runs it stays open;
 * when the turn ends it folds. A search hit forces it open so the matching step exists
 * when the transcript scrolls to it.
 */
export default function TraceSteps({
  steps,
  running,
  query = '',
  activeMatch = null,
}: TraceStepsProps) {
  // null means "follow the turn state": open while running, folded after. A click pins
  // the user's choice so the trace does not reopen or close behind their back.
  const t = useT();
  const [userOpen, setUserOpen] = useState<boolean | null>(null);
  const needle = query.trim();
  const hasMatch = needle !== '' && steps.some((step) => step.text.toLowerCase().includes(needle));
  const open = hasMatch || (userOpen ?? running);
  const label = t.trace.steps(steps.length);
  return (
    <div className="console-trace">
      <span className="console-who sr-only">{t.assistantCommon.assistant}</span>
      <button
        type="button"
        className="trace-toggle"
        aria-expanded={open}
        onClick={() => setUserOpen(!open)}
      >
        <span className={`chevron${open ? ' open' : ''}`} aria-hidden="true">
          ▶
        </span>
        {running ? <span className="live-dot" aria-hidden="true" /> : null}
        <span>{label}</span>
      </button>
      {open ? (
        <div className="trace-steps">
          {steps.map((step) => (
            <div className="trace-step" key={step.id}>
              <Markdown
                source={step.text}
                highlight={hasMatch ? needle : ''}
                activeOccurrence={activeMatch?.itemId === step.id ? activeMatch.occurrence : null}
              />
            </div>
          ))}
        </div>
      ) : null}
    </div>
  );
}
