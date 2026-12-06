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

/** The block type, whichever spelling the store used: user text is `{type,text}`,
 * model blocks are `{Type,Text}`, and a plain `{text}` object has no type at all. */
function blockType(block: Record<string, unknown>): string {
  return String(block.type ?? block.Type ?? '').toLowerCase();
}

function blockText(block: unknown): string {
  if (!block || typeof block !== 'object') return '';
  const record = block as Record<string, unknown>;
  const type = blockType(record);
  // Tool calls and tool results are conversation plumbing, not prose. Rendering their
  // text would turn "[output withheld…]" into a bubble the user never wrote.
  if (type !== '' && type !== 'text') return '';
  if ('Text' in record) return String(record.Text ?? '');
  if ('text' in record) return String(record.text ?? '');
  return '';
}

/** The stored content of a message is a provider Block array or a plain text object. */
function messageText(content: unknown): string {
  if (typeof content === 'string') return content;
  if (!Array.isArray(content)) {
    return content && typeof content === 'object' ? blockText(content) : '';
  }
  return content.map(blockText).filter(Boolean).join('\n');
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

type ThreadItem =
  | { kind: 'message'; message: ConsoleMessage }
  | { kind: 'run'; run: ToolRunDTO };

function createdAt(value: string | undefined): number {
  const parsed = value ? Date.parse(value) : NaN;
  return Number.isNaN(parsed) ? Number.POSITIVE_INFINITY : parsed;
}

/**
 * Messages and tool runs in the order they happened. A run renders before the first
 * message created after it, so each card stays beside the turn that produced it instead
 * of every card stacking at the bottom under later messages.
 */
export function transcriptItems(
  messages: ConsoleMessage[],
  toolRuns: ToolRunDTO[],
): ThreadItem[] {
  const sortedMessages = [...messages].sort((left, right) => left.Seq - right.Seq);
  const sortedRuns = [...toolRuns].sort(
    (left, right) => createdAt(left.CreatedAt) - createdAt(right.CreatedAt),
  );
  const items: ThreadItem[] = [];
  let runIndex = 0;
  for (const message of sortedMessages) {
    while (
      runIndex < sortedRuns.length &&
      createdAt(sortedRuns[runIndex].CreatedAt) < createdAt(message.CreatedAt)
    ) {
      items.push({ kind: 'run', run: sortedRuns[runIndex] });
      runIndex += 1;
    }
    items.push({ kind: 'message', message });
  }
  while (runIndex < sortedRuns.length) {
    items.push({ kind: 'run', run: sortedRuns[runIndex] });
    runIndex += 1;
  }
  return items;
}

/**
 * The stored conversation: messages and command cards interleaved in the order they
 * happened.
 */
export default function Transcript({
  messages,
  toolRuns,
  query = '',
  aiEnabled = false,
  onAnalyze,
}: TranscriptProps) {
  const items = transcriptItems(messages, toolRuns);
  const needle = query.trim().toLowerCase();

  return (
    <div className="console-thread">
      {items.map((item) => {
        if (item.kind === 'run') {
          const run = item.run;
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
        }

        const message = item.message;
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
    </div>
  );
}
