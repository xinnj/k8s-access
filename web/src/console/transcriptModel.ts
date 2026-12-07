import type { ConsoleMessage, ToolRunDTO } from '../api';
import type { SearchItem } from './useTranscriptSearch';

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
  // An analysis turn keeps the full prompt in `text` for the model and the user's own
  // words in `display_text`; the UI shows only what the user typed.
  const display = record.display_text;
  if (typeof display === 'string' && display !== '') return display;
  if ('Text' in record) return String(record.Text ?? '');
  if ('text' in record) return String(record.text ?? '');
  return '';
}

/** The stored content of a message is a provider Block array or a plain text object. */
export function messageText(content: unknown): string {
  if (typeof content === 'string') return content;
  if (!Array.isArray(content)) {
    return content && typeof content === 'object' ? blockText(content) : '';
  }
  return content.map(blockText).filter(Boolean).join('\n');
}

export type ThreadItem =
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
  // A denied run was canceled at the confirmation card and never executed. The row stays
  // in the database for history, but a card here would read as if the command ran.
  const sortedRuns = toolRuns
    .filter((run) => run.Status !== 'denied')
    .sort((left, right) => createdAt(left.CreatedAt) - createdAt(right.CreatedAt));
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

/** The text a tool run contributes to search: its command, and its output unless the
 * output is withheld (a match count must not leak secret text). */
export function runSearchText(run: ToolRunDTO): string {
  return run.Sensitive ? run.Command : `${run.Command}\n${run.Output}`;
}

/** The searchable items in the same order they appear in the transcript. */
export function transcriptSearchItems(
  messages: ConsoleMessage[],
  toolRuns: ToolRunDTO[],
): SearchItem[] {
  const items: SearchItem[] = [];
  for (const item of transcriptItems(messages, toolRuns)) {
    if (item.kind === 'message') {
      if (item.message.Role === 'tool') continue;
      const text = messageText(item.message.Content);
      if (text.trim() !== '') {
        items.push({ kind: 'message', id: item.message.ID, text });
      }
      continue;
    }
    items.push({ kind: 'output', id: item.run.ID, text: runSearchText(item.run) });
  }
  return items;
}
