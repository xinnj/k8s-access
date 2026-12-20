import { useState } from 'react';
import { DownOutlined, RightOutlined } from '@ant-design/icons';
import { useT } from '../i18n';
import { countOccurrences } from './highlight';
import MarkedText from './MarkedText';
import type { MCPCallView } from './transcriptModel';

interface MCPCallCardProps {
  call: MCPCallView;
  /** Search forces a matching card open; the toggle collapses it again by hand. */
  forceOpen?: boolean;
  /** The search term to mark, already trimmed. */
  highlight?: string;
  /** The occurrence to focus, counting server, tool, arguments then output. */
  activeOccurrence?: number | null;
}

type StatusTone = 'awaiting' | 'running' | 'done' | 'failed' | 'denied' | 'interrupted';

function statusTone(call: MCPCallView): StatusTone {
  switch (call.status) {
    case 'awaiting_confirmation':
      return 'awaiting';
    case 'running':
      return 'running';
    case 'failed':
      return 'failed';
    case 'denied':
      return 'denied';
    case 'interrupted':
      return 'interrupted';
    case 'finished':
      return call.isError ? 'failed' : 'done';
    default:
      return call.isError ? 'failed' : 'done';
  }
}

/**
 * One MCP tool call: a compact expandable card. The header names the server, tool and
 * status; the body shows the arguments and result as plain text (React text nodes, never
 * HTML or Markdown). Live cards with an unfinished status start open; stored cards start
 * collapsed and toggle on click.
 */
export default function MCPCallCard({
  call,
  forceOpen = false,
  highlight = '',
  activeOccurrence = null,
}: MCPCallCardProps) {
  const t = useT();
  const live = call.status === 'awaiting_confirmation' || call.status === 'running';
  const [userOpen, setUserOpen] = useState<boolean | null>(null);
  const open = forceOpen || (userOpen ?? live);
  const tone = statusTone(call);
  const term = highlight.trim();

  // Hits are numbered server first, then tool, arguments and output, matching mcpCallText.
  // MarkedText's `active` is that same whole-item occurrence number.
  const serverHits = countOccurrences(call.server, term);
  const toolFirst = serverHits;
  const toolHits = countOccurrences(call.tool, term);
  const argsFirst = toolFirst + toolHits;
  const argHits = countOccurrences(call.arguments, term);
  const outputFirst = argsFirst + argHits;
  // The label is "MCP · <server>"; highlighting only the server name keeps the search
  // occurrences aligned with mcpCallText.
  const prefix = t.mcpCard.server('').trim();
  const resultText = call.output !== '' ? call.output : live ? '…' : '';

  return (
    <div className={`console-mcp-card${open ? ' open' : ''}`}>
      <button
        type="button"
        className="console-mcp-head"
        aria-expanded={open}
        onClick={() => setUserOpen(!open)}
      >
        <span className="console-mcp-chevron" aria-hidden="true">
          {open ? <DownOutlined /> : <RightOutlined />}
        </span>
        <span className="console-mcp-server">
          {prefix !== '' ? <span className="console-mcp-server-prefix">{prefix} </span> : null}
          <MarkedText text={call.server} term={term} active={activeOccurrence} />
        </span>
        <span className="console-mcp-tool">
          <MarkedText
            text={call.tool}
            term={term}
            firstOccurrence={toolFirst}
            active={activeOccurrence}
          />
        </span>
        <span className={`console-mcp-status console-mcp-status-${tone}`}>
          {t.mcpCard[tone]}
        </span>
      </button>
      {open ? (
        <div className="console-mcp-body">
          <div className="console-mcp-label">{t.mcpCard.arguments}</div>
          <pre className="console-mcp-code">
            <MarkedText
              text={call.arguments}
              term={term}
              firstOccurrence={argsFirst}
              active={activeOccurrence}
            />
          </pre>
          <div className="console-mcp-label">{t.mcpCard.result}</div>
          <pre className="console-mcp-code">
            {call.output !== '' ? (
              <MarkedText
                text={call.output}
                term={term}
                firstOccurrence={outputFirst}
                active={activeOccurrence}
              />
            ) : (
              resultText
            )}
          </pre>
          {call.reason !== '' ? <div className="console-mcp-reason">{call.reason}</div> : null}
        </div>
      ) : null}
    </div>
  );
}
