import { useEffect, useRef, useState } from 'react';
import { Tooltip, message } from 'antd';
import { CheckOutlined, CopyOutlined, RollbackOutlined } from '@ant-design/icons';
import {
  copyText,
  type ConsoleMessage,
  type LogSearchDTO,
  type MCPCallDTO,
  type ToolRunDTO,
} from '../api';
import { useLanguage, useT } from '../i18n';
import CommandCard from './CommandCard';
import LogSearchCard from './LogSearchCard';
import MCPCallCard from './MCPCallCard';
import MarkedText from './MarkedText';
import Markdown from './MarkdownView';
import TraceSteps from './TraceSteps';
import { formatDateTime } from './formatTime';
import type { LiveAsk } from './liveAsk';
import type { LiveMCPCall, LiveWait } from './liveMCP';
import {
  logSearchText,
  mcpCallText,
  messageSkill,
  messageText,
  runSearchText,
  transcriptItems,
  type SkillLoad,
} from './transcriptModel';
import type { SearchMatch } from './useTranscriptSearch';

/** The hover-only copy action under a user bubble. */
function CopyMessageButton({ text }: { text: string }) {
  const t = useT();
  const [copied, setCopied] = useState(false);
  const timer = useRef<number | null>(null);

  useEffect(
    () => () => {
      if (timer.current !== null) window.clearTimeout(timer.current);
    },
    [],
  );

  const copy = () => {
    void copyText(text)
      .then(() => {
        setCopied(true);
        if (timer.current !== null) window.clearTimeout(timer.current);
        timer.current = window.setTimeout(() => setCopied(false), 1600);
      })
      .catch(() => {
        void message.error(t.transcript.copyFailed);
      });
  };

  return (
    <Tooltip title={copied ? t.common.copied : t.common.copy}>
      <button
        type="button"
        className="console-copy"
        aria-label={t.transcript.copyMessage}
        onClick={copy}
      >
        {copied ? <CheckOutlined /> : <CopyOutlined />}
      </button>
    </Tooltip>
  );
}

interface TranscriptProps {
  messages: ConsoleMessage[];
  toolRuns: ToolRunDTO[];
  /** The conversation's stored log searches, interleaved after their tool calls. */
  logSearches?: LogSearchDTO[];
  /** Skill loads that happened during the running turn, before the reload. */
  liveSkills?: SkillLoad[];
  /** The conversation's stored MCP calls, interleaved after their tool calls. */
  mcpCalls?: MCPCallDTO[];
  /** MCP calls that happened during the running turn, before the reload. */
  liveMCP?: LiveMCPCall[];
  /** Wait lines that happened during the running turn, before the reload. */
  liveWaits?: LiveWait[];
  /** ask_user question and answer items from the running turn, before the reload. */
  liveAsks?: LiveAsk[];
  /** Lower-case search text; a card that contains it is forced open. */
  query?: string;
  /** The occurrence the search arrows are pointing at, so it can be focused. */
  activeMatch?: SearchMatch | null;
  /** Whether the conversation can reach the model, so analysis is possible. */
  aiEnabled?: boolean;
  /** True while the assistant turn that produced the last trace is still running. */
  turnRunning?: boolean;
  onQuote?: (run: ToolRunDTO) => void;
  /** Restore the conversation to the end of the run that starts with this message. */
  onRestore?: (runMessageId: string) => void;
  /** True while a run is active; restoring waits until it ends. */
  restoreDisabled?: boolean;
}

/**
 * The stored conversation: messages and command cards interleaved in the order they
 * happened. Search marks every occurrence and scrolls the active one into view.
 */
export default function Transcript({
  messages,
  toolRuns,
  logSearches = [],
  liveSkills = [],
  mcpCalls = [],
  liveMCP = [],
  liveWaits = [],
  liveAsks = [],
  query = '',
  activeMatch = null,
  aiEnabled = false,
  turnRunning = false,
  onQuote,
  onRestore,
  restoreDisabled = false,
}: TranscriptProps) {
  const t = useT();
  const { language } = useLanguage();
  const items = transcriptItems(
    messages,
    toolRuns,
    logSearches,
    liveSkills,
    mcpCalls,
    liveMCP,
    liveWaits,
    liveAsks,
  );
  const lastTraceId = [...items].reverse().find((item) => item.kind === 'trace')?.id ?? '';
  // A run can be restored only when a later run exists to remove.
  const restorable = new Set<string>();
  let laterRun = false;
  for (let index = items.length - 1; index >= 0; index--) {
    const item = items[index];
    if (item.kind !== 'message') continue;
    const message = item.message;
    if (
      message.Role !== 'user' ||
      message.ID.startsWith('pending-') ||
      messageText(message.Content).trim() === ''
    ) {
      continue;
    }
    if (laterRun) restorable.add(message.ID);
    laterRun = true;
  }
  const needle = query.trim();
  const threadRef = useRef<HTMLDivElement | null>(null);

  // Follow the search cursor: whenever it moves, bring the active hit into the middle of
  // the transcript. A card that holds a match renders open (forceOpen), so its mark exists
  // by the time this effect runs.
  useEffect(() => {
    if (needle === '' || !activeMatch) return;
    const mark = threadRef.current?.querySelector('mark.search-current');
    mark?.scrollIntoView({ block: 'center' });
  }, [needle, activeMatch?.itemId, activeMatch?.occurrence]);

  return (
    <div className="console-thread" ref={threadRef}>
      {items.map((item) => {
        if (item.kind === 'run') {
          const run = item.run;
          const hasMatch = needle !== '' && runSearchText(run).toLowerCase().includes(needle);
          const activeOccurrence =
            activeMatch?.itemId === run.ID ? activeMatch.occurrence : null;
          return (
            <CommandCard
              key={run.ID}
              run={run}
              forceOpen={hasMatch}
              highlight={hasMatch ? needle : ''}
              activeOccurrence={activeOccurrence}
              aiEnabled={aiEnabled}
              onQuote={onQuote}
            />
          );
        }

        // The turn's step sentences, folded into one quiet line. It opens while the turn
        // runs (or when search finds a step) and folds once the turn ends.
        if (item.kind === 'trace') {
          return (
            <TraceSteps
              key={item.id}
              steps={item.steps}
              running={turnRunning && item.id === lastTraceId}
              query={query}
              activeMatch={activeMatch}
            />
          );
        }

        if (item.kind === 'skill') {
          return (
            <div key={item.id} className="console-skill-line" role="note">
              <span className="console-skill-line-icon" aria-hidden="true">✦</span>
              {item.file
                ? t.transcript.skillLoadedFile(item.name, item.file)
                : t.transcript.skillLoaded(item.name)}
            </div>
          );
        }

        if (item.kind === 'log') {
          const search = item.search;
          // The same text transcriptSearchItems indexes, so the occurrence numbers agree.
          const text = logSearchText(search);
          const hasMatch = needle !== '' && text.toLowerCase().includes(needle);
          const activeOccurrence =
            activeMatch?.itemId === search.id ? activeMatch.occurrence : null;
          return (
            <LogSearchCard
              key={search.id}
              search={search}
              forceOpen={hasMatch}
              highlight={hasMatch ? needle : ''}
              activeOccurrence={activeOccurrence}
            />
          );
        }

        if (item.kind === 'mcp') {
          const call = item.call;
          // The same text transcriptSearchItems indexes, so the occurrence numbers agree.
          const hasMatch =
            needle !== '' && mcpCallText(call).toLowerCase().includes(needle);
          const activeOccurrence =
            activeMatch?.itemId === call.id ? activeMatch.occurrence : null;
          return (
            <MCPCallCard
              key={item.id}
              call={call}
              forceOpen={hasMatch}
              highlight={hasMatch ? needle : ''}
              activeOccurrence={activeOccurrence}
            />
          );
        }

        if (item.kind === 'wait') {
          return (
            <div
              key={item.id}
              className={`console-wait-line${item.status === 'interrupted' ? ' interrupted' : ''}`}
              role="note"
            >
              {item.status === 'interrupted'
                ? t.transcript.waitInterrupted
                : t.transcript.waited(item.seconds)}
            </div>
          );
        }

        if (item.kind === 'ask') {
          return (
            <div
              key={item.id}
              className={`console-ask-line${item.status === 'interrupted' ? ' interrupted' : ''}`}
              role="note"
            >
              <span className="console-ask-question">{t.transcript.asked(item.question)}</span>
              {item.status === 'answered' ? (
                <span className="console-ask-answer">{t.transcript.answered(item.answer)}</span>
              ) : item.status === 'interrupted' ? (
                <span className="console-ask-answer">{t.transcript.notAnswered}</span>
              ) : null}
            </div>
          );
        }

        const message = item.message;
        if (message.Role === 'tool') return null;
        const text = messageText(message.Content);
        // A model turn that only called tools has no text; the command card for that run
        // already represents it, so an empty "Assistant" block would be pure noise.
        if (text.trim() === '') return null;
        const hasMatch = needle !== '' && text.toLowerCase().includes(needle);
        const activeOccurrence =
          activeMatch?.itemId === message.ID ? activeMatch.occurrence : null;
        const isUser = message.Role === 'user';
        const pinnedSkill = isUser ? messageSkill(message.Content) : '';
        return (
          <div key={message.ID} className={`console-msg${isUser ? ' user' : ' assistant'}`}>
            {/* The user's input is a balloon; the assistant's answer is plain text.
                The roles stay in the DOM for screen readers, visually hidden. */}
            {isUser ? (
              <>
                {pinnedSkill !== '' ? (
                  <Tooltip title={t.transcript.userSkillTooltip(pinnedSkill)}>
                    <span
                      className="console-user-skill"
                      aria-label={t.transcript.userSkillTooltip(pinnedSkill)}
                    >
                      <span aria-hidden="true">✦</span>
                      <span className="console-user-skill-name">{pinnedSkill}</span>
                    </span>
                  </Tooltip>
                ) : null}
                <div className={`console-bubble${hasMatch ? ' search-hit' : ''}`}>
                  <span className="console-who sr-only">{t.transcript.you}</span>
                  <p>
                    <MarkedText
                      text={text}
                      term={hasMatch ? needle : ''}
                      active={activeOccurrence}
                    />
                  </p>
                </div>
                <div className="console-bubble-meta">
                  <span className="console-bubble-time">{formatDateTime(message.CreatedAt, language)}</span>
                  <CopyMessageButton text={text} />
                  {restorable.has(message.ID) && onRestore ? (
                    <Tooltip title={t.transcript.restoreRun}>
                      <button
                        type="button"
                        className="console-copy"
                        aria-label={t.transcript.restoreRun}
                        disabled={restoreDisabled}
                        onClick={() => onRestore(message.ID)}
                      >
                        <RollbackOutlined />
                      </button>
                    </Tooltip>
                  ) : null}
                </div>
              </>
            ) : (
              <div className="console-answer">
                <span className="console-who sr-only">{t.transcript.assistant}</span>
                <Markdown
                  source={text}
                  highlight={hasMatch ? needle : ''}
                  activeOccurrence={activeOccurrence}
                />
              </div>
            )}
          </div>
        );
      })}
    </div>
  );
}
