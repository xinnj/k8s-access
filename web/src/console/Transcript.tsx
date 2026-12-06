import type { ConsoleMessage, ToolRunDTO } from '../api';
import CommandCard from './CommandCard';
import Markdown from './MarkdownView';
import type { SearchItem } from './useTranscriptSearch';

interface TranscriptProps {
  messages: ConsoleMessage[];
  toolRuns: ToolRunDTO[];
  /** Lower-case search text; a card that contains it is forced open. */
  query?: string;
  /** Whether the conversation can reach the model, so analysis is possible. */
  aiEnabled?: boolean;
  onAnalyze?: (run: ToolRunDTO) => void;
}

/** The stored content of a message is a provider Block array or a plain text object. */
function messageText(content: unknown): string {
  if (typeof content === 'string') return content;
  if (!Array.isArray(content)) {
    if (content && typeof content === 'object' && 'text' in content) {
      return String((content as { text: unknown }).text ?? '');
    }
    return '';
  }
  return content
    .map((block) => {
      if (block && typeof block === 'object' && 'Text' in block) {
        return String((block as { Text: unknown }).Text ?? '');
      }
      if (block && typeof block === 'object' && 'text' in block) {
        return String((block as { text: unknown }).text ?? '');
      }
      return '';
    })
    .filter(Boolean)
    .join('\n');
}

/** The searchable text an item contributes, used to build the search index. */
export function transcriptSearchItems(
  messages: ConsoleMessage[],
  toolRuns: ToolRunDTO[],
): SearchItem[] {
  const items: SearchItem[] = [];
  for (const message of messages) {
    if (message.Role === 'tool') continue;
    const text = messageText(message.Content);
    if (text) items.push({ kind: 'message', id: message.ID, text });
  }
  for (const run of toolRuns) {
    items.push({ kind: 'output', id: run.ID, text: `${run.Command}\n${run.Output}` });
  }
  return items;
}

/**
 * The stored conversation: messages in order, with each tool run rendered as a command
 * card.
 */
export default function Transcript({
  messages,
  toolRuns,
  query = '',
  aiEnabled = false,
  onAnalyze,
}: TranscriptProps) {
  const sorted = [...messages].sort((left, right) => left.Seq - right.Seq);
  const needle = query.trim().toLowerCase();
  return (
    <div className="console-thread">
      {sorted.map((message) => {
        if (message.Role === 'tool') return null;
        const text = messageText(message.Content);
        // A model turn that only called tools has no text; the command card for that run
        // already represents it, so an empty "Assistant" bubble would be pure noise.
        if (text.trim() === '') return null;
        const hit = needle !== '' && text.toLowerCase().includes(needle);
        return (
          <div
            key={message.ID}
            className={`console-msg${message.Role === 'user' ? ' user' : ''}`}
          >
            <div className={`console-bubble${hit ? ' search-hit' : ''}`}>
              <div className="console-who">{message.Role === 'user' ? 'You' : 'Assistant'}</div>
              {message.Role === 'assistant' ? <Markdown source={text} /> : <p>{text}</p>}
            </div>
          </div>
        );
      })}
      {toolRuns.map((run) => {
        const hit =
          needle !== '' &&
          `${run.Command}\n${run.Output}`.toLowerCase().includes(needle);
        return (
          <CommandCard
            key={run.ID}
            run={run}
            forceOpen={hit}
            highlight={hit ? query.trim() : ''}
            aiEnabled={aiEnabled}
            onAnalyze={onAnalyze}
          />
        );
      })}
    </div>
  );
}
