import { useEffect, useRef } from 'react';
import type { ConsoleMessage, ToolRunDTO } from '../api';
import CommandCard from './CommandCard';
import MarkedText from './MarkedText';
import Markdown from './MarkdownView';
import { messageText, runSearchText, transcriptItems } from './transcriptModel';
import type { SearchMatch } from './useTranscriptSearch';

interface TranscriptProps {
  messages: ConsoleMessage[];
  toolRuns: ToolRunDTO[];
  /** Lower-case search text; a card that contains it is forced open. */
  query?: string;
  /** The occurrence the search arrows are pointing at, so it can be focused. */
  activeMatch?: SearchMatch | null;
  /** Whether the conversation can reach the model, so analysis is possible. */
  aiEnabled?: boolean;
  onQuote?: (run: ToolRunDTO) => void;
}

/**
 * The stored conversation: messages and command cards interleaved in the order they
 * happened. Search marks every occurrence and scrolls the active one into view.
 */
export default function Transcript({
  messages,
  toolRuns,
  query = '',
  activeMatch = null,
  aiEnabled = false,
  onQuote,
}: TranscriptProps) {
  const items = transcriptItems(messages, toolRuns);
  const needle = query.trim();
  const threadRef = useRef<HTMLDivElement | null>(null);
  // Option A: cards do not reset a sender run. Only the first assistant bubble of a run
  // shows the icon; user bubbles never show a visible label.
  let lastVisibleRole: string | null = null;
  const senderIcon = (
    <span className="console-sender" title="Assistant" aria-hidden="true">
      {/* A provider-neutral sparkle, legible at the transcript's small size. */}
      <svg viewBox="0 0 1024 1024" className="console-sender-glyph" focusable="false">
        <path
          fill="currentColor"
          d="M512 64C544 320 704 480 960 512C704 544 544 704 512 960C480 704 320 544 64 512C320 480 480 320 512 64Z"
        />
      </svg>
    </span>
  );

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

        // The purpose sentence is a normal assistant message: the step the model took
        // before its command. Intermediate steps have no card, only this text.
        if (item.kind === 'thinking') {
          const text = item.text;
          const hasMatch = needle !== '' && text.toLowerCase().includes(needle);
          const activeOccurrence =
            activeMatch?.itemId === item.id ? activeMatch.occurrence : null;
          const showSender = lastVisibleRole !== 'assistant';
          lastVisibleRole = 'assistant';
          return (
            <div key={item.id} className="console-msg">
              <div className={`console-bubble${hasMatch ? ' search-hit' : ''}`}>
                {showSender ? senderIcon : null}
                <span className="console-who sr-only">Assistant</span>
                <Markdown
                  source={text}
                  highlight={hasMatch ? needle : ''}
                  activeOccurrence={activeOccurrence}
                />
              </div>
            </div>
          );
        }

        const message = item.message;
        if (message.Role === 'tool') return null;
        const text = messageText(message.Content);
        // A model turn that only called tools has no text; the command card for that run
        // already represents it, so an empty "Assistant" bubble would be pure noise.
        if (text.trim() === '') return null;
        const hasMatch = needle !== '' && text.toLowerCase().includes(needle);
        const activeOccurrence =
          activeMatch?.itemId === message.ID ? activeMatch.occurrence : null;
        const showSender = message.Role === 'assistant' && lastVisibleRole !== 'assistant';
        lastVisibleRole = message.Role;
        return (
          <div
            key={message.ID}
            className={`console-msg${message.Role === 'user' ? ' user' : ''}`}
          >
            <div className={`console-bubble${hasMatch ? ' search-hit' : ''}`}>
              {showSender ? senderIcon : null}
              {/* Spoken by screen readers on every bubble; only the icon above is visible. */}
              <span className="console-who sr-only">
                {message.Role === 'user' ? 'You' : 'Assistant'}
              </span>
              {message.Role === 'assistant' ? (
                <Markdown
                  source={text}
                  highlight={hasMatch ? needle : ''}
                  activeOccurrence={activeOccurrence}
                />
              ) : (
                <p>
                  <MarkedText
                    text={text}
                    term={hasMatch ? needle : ''}
                    active={activeOccurrence}
                  />
                </p>
              )}
            </div>
          </div>
        );
      })}
    </div>
  );
}
