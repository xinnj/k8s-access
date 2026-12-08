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

/**
 * The cards the transcript shows. A user input that takes several model commands is one
 * thinking turn: only its final command keeps a card; the earlier steps live in the
 * thinking panel while the turn runs. Typed commands always keep their card.
 */
export function visibleRuns(
  messages: ConsoleMessage[],
  runs: ToolRunDTO[],
): ToolRunDTO[] {
  // Real user turns only: a tool result and the optimistic echo are not user input.
  const turns = messages
    .filter(
      (message) =>
        message.Role === 'user' &&
        !message.ID.startsWith('pending-') &&
        messageText(message.Content).trim() !== '',
    )
    .sort((left, right) => createdAt(left.CreatedAt) - createdAt(right.CreatedAt));

  const lastAssistant = new Map<string, ToolRunDTO>();
  const keep = new Set<string>();
  for (const run of runs) {
    if (run.Initiator !== 'assistant') {
      keep.add(run.ID);
      continue;
    }
    let turn = '';
    for (const message of turns) {
      if (createdAt(message.CreatedAt) <= createdAt(run.CreatedAt)) turn = message.ID;
      else break;
    }
    if (turn === '') {
      // The user message is not loaded yet; keeping the card is safer than hiding it.
      keep.add(run.ID);
      continue;
    }
    const previous = lastAssistant.get(turn);
    if (!previous || createdAt(previous.CreatedAt) <= createdAt(run.CreatedAt)) {
      lastAssistant.set(turn, run);
    }
  }
  for (const run of lastAssistant.values()) keep.add(run.ID);
  return runs.filter((run) => keep.has(run.ID));
}

function createdAt(value: string | undefined): number {
  const parsed = value ? Date.parse(value) : NaN;
  return Number.isNaN(parsed) ? Number.POSITIVE_INFINITY : parsed;
}

/** Tool call ids in one message, in the order the model listed them. */
function toolCallIDs(content: unknown): string[] {
  if (!Array.isArray(content)) return [];
  const ids: string[] = [];
  for (const block of content) {
    if (!block || typeof block !== 'object') continue;
    const record = block as Record<string, unknown>;
    if (blockType(record) !== 'tool_call') continue;
    const id = String(record.ToolCallID ?? record.tool_call_id ?? '');
    if (id !== '') ids.push(id);
  }
  return ids;
}

/**
 * Messages and tool runs in the order they happened. A run belongs to the assistant
 * message whose tool call it executed. That message is saved after the whole turn, so
 * its timestamp is later than the run's; matching the tool call id keeps the narration
 * before its card. Runs without a matching message (typed commands, the live card) still
 * interleave by time.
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

  const byToolCall = new Map<string, ToolRunDTO[]>();
  for (const run of sortedRuns) {
    if (!run.ToolCallID) continue;
    const runs = byToolCall.get(run.ToolCallID);
    if (runs) runs.push(run);
    else byToolCall.set(run.ToolCallID, [run]);
  }
  const grouped = new Set<string>();
  for (const message of sortedMessages) {
    for (const id of toolCallIDs(message.Content)) {
      for (const run of byToolCall.get(id) ?? []) grouped.add(run.ID);
    }
  }

  const items: ThreadItem[] = [];
  const placed = new Set<string>();
  let runIndex = 0;
  for (const message of sortedMessages) {
    while (runIndex < sortedRuns.length) {
      const run = sortedRuns[runIndex];
      // A grouped run is placed after the message that announced it, not by time.
      if (placed.has(run.ID) || grouped.has(run.ID)) {
        runIndex += 1;
        continue;
      }
      if (createdAt(run.CreatedAt) < createdAt(message.CreatedAt)) {
        items.push({ kind: 'run', run });
        placed.add(run.ID);
        runIndex += 1;
      } else {
        break;
      }
    }
    items.push({ kind: 'message', message });
    // The narration comes first; the card is the tool call it announced.
    for (const id of toolCallIDs(message.Content)) {
      for (const run of byToolCall.get(id) ?? []) {
        if (placed.has(run.ID)) continue;
        items.push({ kind: 'run', run });
        placed.add(run.ID);
      }
    }
  }
  while (runIndex < sortedRuns.length) {
    const run = sortedRuns[runIndex];
    if (!placed.has(run.ID)) {
      items.push({ kind: 'run', run });
      placed.add(run.ID);
    }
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
