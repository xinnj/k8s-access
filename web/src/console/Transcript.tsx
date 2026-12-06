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
  onAnalyze?: (run: ToolRunDTO) => void;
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
  onAnalyze,
}: TranscriptProps) {
  const items = transcriptItems(messages, toolRuns);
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
              onAnalyze={onAnalyze}
            />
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
        return (
          <div
            key={message.ID}
            className={`console-msg${message.Role === 'user' ? ' user' : ''}`}
          >
            <div className={`console-bubble${hasMatch ? ' search-hit' : ''}`}>
              <div className="console-who">{message.Role === 'user' ? 'You' : 'Assistant'}</div>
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
