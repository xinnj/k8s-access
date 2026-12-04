import { useEffect, useState } from 'react';
import { Button, message } from 'antd';
import { copyText, type ToolRunDTO } from '../api';

interface CommandCardProps {
  run: ToolRunDTO;
  liveOutput?: string;
  running?: boolean;
  /** Search forced this card open; collapsing it by hand still works. */
  forceOpen?: boolean;
  /** The search term to mark inside the output, already trimmed. */
  highlight?: string;
  /** The conversation can reach the model, so analysis is possible at all. */
  aiEnabled?: boolean;
  /** Called with the run when the user asks the AI about the output. */
  onAnalyze?: (run: ToolRunDTO) => void;
}

/** Wraps every case-insensitive match of `term` in a <mark>, splitting the text only. */
function highlightText(text: string, term: string) {
  if (term === '') return text;
  const needle = term.toLowerCase();
  const parts: Array<string | { hit: string }> = [];
  let rest = text;
  let at = rest.toLowerCase().indexOf(needle);
  while (at !== -1) {
    if (at > 0) parts.push(rest.slice(0, at));
    parts.push({ hit: rest.slice(at, at + needle.length) });
    rest = rest.slice(at + needle.length);
    at = rest.toLowerCase().indexOf(needle);
  }
  parts.push(rest);
  return parts.map((part, index) =>
    typeof part === 'string' ? (
      part
    ) : (
      <mark key={index} className="search-hit">
        {part.hit}
      </mark>
    ),
  );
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
  aiEnabled = false,
  onAnalyze,
}: CommandCardProps) {
  const [open, setOpen] = useState(false);
  useEffect(() => {
    if (forceOpen) setOpen(true);
  }, [forceOpen]);
  const output = liveOutput ?? run.Output;
  // D40: any finished typed command the user can see offers analysis, not only failures.
  // D41: sensitive output is never offered. A model-initiated run needs no offer, because
  // the model already saw its own output under the normal rules.
  const canAnalyze =
    aiEnabled &&
    Boolean(onAnalyze) &&
    run.Initiator === 'user' &&
    run.Sensitive === false &&
    run.Status === 'finished';
  const badgeClass =
    run.Status === 'finished'
      ? 'done'
      : run.Status === 'awaiting_confirmation'
        ? 'confirm'
        : 'live';
  const initiatedBy = run.Initiator === 'user' ? 'you' : 'assistant';

  return (
    <div className={`cmd cmd-${badgeClass}`}>
      <div className="cmd-top">
        <span className="cmd-purpose">{run.Command.split(/\s+/).slice(1).join(' ') || run.Command}</span>
        <span className={`badge ${run.Classification === 'read_only' ? 'ro' : 'mut'}`}>
          {run.Classification === 'read_only' ? 'read-only' : 'changes the cluster'}
        </span>
        <span className="badge init">{initiatedBy}</span>
        {running ? (
          <span className="badge run">running</span>
        ) : run.ExitCode !== undefined && run.ExitCode !== null ? (
          <span className="badge done">
            {run.ExitCode === 0 ? 'exit 0' : `exit ${run.ExitCode}`}
          </span>
        ) : null}
      </div>
      <div className="cmd-line">
        <span className="prompt">$ </span>
        {run.Command}
      </div>
      {run.Sensitive ? (
        <div className="cmd-out withheld">Output is not sent to AI because it may contain Secrets.</div>
      ) : (
        <div className={`cmd-out${open ? ' open' : ''}`}>
          <pre>{output ? highlightText(output, highlight) : 'No output yet.'}</pre>
        </div>
      )}
      <div className="cmd-foot">
        <span>
          {run.OutputBytes} bytes
          {run.Sensitive ? ' · not sent to AI' : ''}
        </span>
        <span className="cmd-acts">
          {canAnalyze ? (
            <Button size="small" type="link" onClick={() => onAnalyze?.(run)}>
              Ask the AI about this
            </Button>
          ) : null}
          <Button
            size="small"
            type="link"
            onClick={() => {
              void copyText(run.Command).then(() => message.success('Copied.'));
            }}
          >
            Copy
          </Button>
          {run.Sensitive ? null : (
            <Button size="small" type="link" onClick={() => setOpen((value) => !value)}>
              {open ? 'Collapse' : 'Expand'}
            </Button>
          )}
        </span>
      </div>
    </div>
  );
}
