import { useState } from 'react';
import { Button } from 'antd';
import type { ToolRunDTO } from '../api';
import { useT } from '../i18n';
import { countOccurrences } from './highlight';
import MarkedText from './MarkedText';
import OutputBody from './OutputBody';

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
  const t = useT();
  const output = liveOutput ?? run.Output;
  // The shared output body reports when the reader's own Expand needs the card's full
  // width; the card owns the class so its border and header widen with the box.
  const [wide, setWide] = useState(false);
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
  const initiatedBy =
    run.Initiator === 'user' ? t.assistantCommon.you : t.assistantCommon.assistantLower;
  const footNote = (
    <>
      {t.commandCard.bytes(String(run.OutputBytes))}
      {idle ? ` · ${t.commandCard.idleNote}` : ''}
      {run.Sensitive ? ` · ${t.commandCard.sensitiveNote}` : ''}
    </>
  );

  return (
    <div className={`cmd cmd-${badgeClass}${wide ? ' cmd-wide' : ''}`}>
      <div className="cmd-top">
        {/* A card records the command; the model's thinking is narrated in the conversation. */}
        <span className={`badge ${run.Classification === 'read_only' ? 'ro' : 'mut'}`}>
          {run.Classification === 'read_only' ? t.assistantCommon.readOnly : t.assistantCommon.changesCluster}
        </span>
        <span className="badge init">{initiatedBy}</span>
        {isRunning ? (
          <span className="badge run">{t.assistantCommon.running}</span>
        ) : stopped || idle ? (
          <span className="badge stopped">{t.assistantCommon.stopped}</span>
        ) : run.ExitCode !== undefined && run.ExitCode !== null ? (
          <span className="badge done">
            {t.commandCard.exit(run.ExitCode)}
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
        <>
          <div className="cmd-out withheld">{t.commandCard.withheld}</div>
          <div className="cmd-foot">
            <span>{footNote}</span>
            <span className="cmd-acts" />
          </div>
        </>
      ) : (
        <OutputBody
          text={output}
          forceOpen={forceOpen}
          highlight={term}
          firstOccurrence={commandHits}
          activeOccurrence={activeInOutput}
          emptyLabel={stopped ? t.commandCard.stoppedBeforeOutput : t.commandCard.noOutputYet}
          follow={isRunning || stopped}
          copyable={run.Output !== ''}
          copyValue={run.Output}
          leading={<span>{footNote}</span>}
          actions={
            canAnalyze ? (
              <Button size="small" type="link" onClick={() => onQuote?.(run)}>
                {t.commandCard.askAi}
              </Button>
            ) : null
          }
          onWideChange={setWide}
        />
      )}
    </div>
  );
}
