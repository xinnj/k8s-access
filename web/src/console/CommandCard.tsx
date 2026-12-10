import { useEffect, useRef, useState } from 'react';
import { Button, message } from 'antd';
import { copyText, type ToolRunDTO } from '../api';
import { isAtBottom } from './followScroll';
import { countOccurrences } from './highlight';
import MarkedText from './MarkedText';

interface CommandCardProps {
  run: ToolRunDTO;
  liveOutput?: string;
  running?: boolean;
  /** Search forces a matching card open; the toggle collapses it again by hand. */
  forceOpen?: boolean;
  /** The search term to mark inside the command and output, already trimmed. */
  highlight?: string;
  /** The occurrence to focus, counting the command's hits before the output's. */
  activeOccurrence?: number | null;
  /** The conversation can reach the model, so analysis is possible at all. */
  aiEnabled?: boolean;
  /** Called with the run when the user asks the AI about the output. */
  onQuote?: (run: ToolRunDTO) => void;
}

/**
 * One command, whether it came from the model or the user. The initiator badge is the only
 * place the two differ after the fact, so it must not be dropped.
 */
export default function CommandCard({
  run,
  liveOutput,
  running = false,
  forceOpen = false,
  highlight = '',
  activeOccurrence = null,
  aiEnabled = false,
  onQuote,
}: CommandCardProps) {
  const [open, setOpen] = useState(false);
  // Search forces a matching card open in the same render, so its mark is in the DOM
  // before the transcript tries to scroll to it.
  const expanded = open || forceOpen;
  const output = liveOutput ?? run.Output;
  const outRef = useRef<HTMLDivElement | null>(null);
  const [clipped, setClipped] = useState({ vertical: false, horizontal: false });

  // Expand is only useful when the collapsed box actually hides part of the output.
  // Measure both axes while collapsed and keep the last result while open, so the link
  // stays available as Collapse. A reader who expands a sideways-cut card gets a wider
  // card, not wrapped lines: the pre formatting is the point of command output.
  useEffect(() => {
    if (expanded || run.Sensitive) return;
    const box = outRef.current;
    if (!box) return;
    const measure = () =>
      setClipped({
        vertical: box.scrollHeight > box.clientHeight + 1,
        horizontal: box.scrollWidth > box.clientWidth + 1,
      });
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(box);
    return () => observer.disconnect();
  }, [expanded, output, run.Sensitive]);
  const hidden = clipped.vertical || clipped.horizontal;
  // Only the reader's own expand widens the card out of the 960 column; a search-forced
  // open still keeps the conversation's edges.
  const wide = open && clipped.horizontal;
  // Hits are numbered command first, then output, matching the search item's text.
  const term = highlight.trim();
  const commandHits = countOccurrences(run.Command, term);
  const activeInCommand =
    activeOccurrence !== null && activeOccurrence < commandHits ? activeOccurrence : null;
  const activeInOutput =
    activeOccurrence !== null && activeOccurrence >= commandHits
      ? activeOccurrence - commandHits
      : null;
  // D40: any finished typed command the user can see offers analysis, not only failures.
  // D41: sensitive output is never offered. A model-initiated run needs no offer, because
  // the model already saw its own output under the normal rules.
  const canAnalyze =
    aiEnabled &&
    Boolean(onQuote) &&
    run.Initiator === 'user' &&
    run.Sensitive === false &&
    run.Status === 'finished';
  // An interrupted run was stopped before it finished; drawn as "live" the card looks
  // like the command is still running.
  const stopped = run.Status === 'interrupted';
  // A follow the executor stopped for silence is a stop, not a failure: the exit code
  // would read as a crash, so the card shows the reason instead.
  const idle = run.FinishReason === 'idle';
  // A stored row still marked running (started by another tab) or the live row built
  // from stream events both carry the running badge (D77).
  const isRunning = running || run.Status === 'running';
  const badgeClass =
    run.Status === 'awaiting_confirmation'
      ? 'confirm'
      : stopped || idle
        ? 'stopped'
        : run.Status === 'finished'
          ? 'done'
          : 'live';
  const initiatedBy = run.Initiator === 'user' ? 'you' : 'assistant';

  // The output box follows its own bottom while the reader stays at the bottom. A live
  // follow starts following, and a stopped follow reopens at the lines that were being
  // watched; every other stored card opens at its top.
  const followBottom = useRef(isRunning || stopped);
  useEffect(() => {
    const box = outRef.current;
    if (!box || !followBottom.current) return;
    box.scrollTop = box.scrollHeight;
  }, [output, expanded]);

  return (
    <div className={`cmd cmd-${badgeClass}${wide ? ' cmd-wide' : ''}`}>
      <div className="cmd-top">
        {/* A card records the command; the model's thinking is narrated in the conversation. */}
        <span className={`badge ${run.Classification === 'read_only' ? 'ro' : 'mut'}`}>
          {run.Classification === 'read_only' ? 'read-only' : 'changes the cluster'}
        </span>
        <span className="badge init">{initiatedBy}</span>
        {isRunning ? (
          <span className="badge run">running</span>
        ) : stopped || idle ? (
          <span className="badge stopped">stopped</span>
        ) : run.ExitCode !== undefined && run.ExitCode !== null ? (
          <span className="badge done">
            {run.ExitCode === 0 ? 'exit 0' : `exit ${run.ExitCode}`}
          </span>
        ) : null}
      </div>
      <div className="cmd-line">
        <span className="prompt">$ </span>
        <MarkedText
          text={run.Command}
          term={term}
          firstOccurrence={0}
          active={activeInCommand}
        />
      </div>
      {run.Sensitive ? (
        <div className="cmd-out withheld">Output is not sent to AI because it may contain Secrets.</div>
      ) : (
        <div
          className={`cmd-out${expanded ? ' open' : ''}`}
          ref={outRef}
          // Scrolling up detaches from the end; returning to the bottom re-attaches.
          onScroll={(event) => {
            const box = event.currentTarget;
            followBottom.current = isAtBottom(box.scrollTop, box.scrollHeight, box.clientHeight);
          }}
        >
          <pre>
            {output ? (
              <MarkedText
                text={output}
                term={term}
                firstOccurrence={commandHits}
                active={activeInOutput}
              />
            ) : stopped ? (
              'Stopped before it produced output.'
            ) : (
              'No output yet.'
            )}
          </pre>
        </div>
      )}
      <div className="cmd-foot">
        <span>
          {run.OutputBytes} bytes
          {idle ? ' · stopped after 5 minutes without output' : ''}
          {run.Sensitive ? ' · not sent to AI' : ''}
        </span>
        <span className="cmd-acts">
          {canAnalyze ? (
            <Button size="small" type="link" onClick={() => onQuote?.(run)}>
              Ask the AI about this
            </Button>
          ) : null}
          {run.Sensitive || run.Output === '' ? null : (
            <Button
              size="small"
              type="link"
              onClick={() => {
                // The output is the artifact people take out of a card; the command
                // stays selectable in the card for anyone who wants to rerun it.
                void copyText(run.Output)
                  .then(() => message.success('Copied.'))
                  .catch(() => message.error('Copy failed.'));
              }}
            >
              Copy output
            </Button>
          )}
          {run.Sensitive || !hidden ? null : (
            <Button size="small" type="link" onClick={() => setOpen((value) => !value)}>
              {expanded ? 'Collapse' : 'Expand'}
            </Button>
          )}
        </span>
      </div>
    </div>
  );
}
