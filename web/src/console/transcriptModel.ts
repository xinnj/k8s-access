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

export interface TraceStep {
  /** The run's step id (`thinking-<run id>`), used by search. */
  id: string;
  text: string;
}

export type ThreadItem =
  | { kind: 'message'; message: ConsoleMessage }
  | { kind: 'trace'; id: string; steps: TraceStep[] }
  | { kind: 'run'; run: ToolRunDTO };

/**
 * Marks the runs whose card must not render. A card belongs to the user-visible result:
 * a display command that ends its user turn. An analysis command's output went to the
 * model, so it never keeps a card, and neither do the turn's earlier steps. Their purpose
 * sentences are still shown as conversation steps.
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

  const turnOf = (run: ToolRunDTO): string => {
    let turn = '';
    for (const message of turns) {
      if (createdAt(message.CreatedAt) <= createdAt(run.CreatedAt)) turn = message.ID;
      else break;
    }
    return turn;
  };

  const lastAssistant = new Map<string, ToolRunDTO>();
  for (const run of runs) {
    if (run.Initiator !== 'assistant') continue;
    const turn = turnOf(run);
    if (turn === '') continue;
    const previous = lastAssistant.get(turn);
    if (!previous || createdAt(previous.CreatedAt) <= createdAt(run.CreatedAt)) {
      lastAssistant.set(turn, run);
    }
  }

  return runs.map((run) => {
    if (run.Initiator !== 'assistant') return run;
    const turn = turnOf(run);
    const final = turn === '' ? undefined : lastAssistant.get(turn);
    // Analysis output goes to the model, never to a card; a display run keeps its card
    // only when it ends the turn. A live run may carry its own hide decision.
    const hidden =
      run.HideCard === true ||
      run.Mode === 'analysis' ||
      (final !== undefined && final.ID !== run.ID);
    return hidden ? { ...run, HideCard: true } : run;
  });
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

/** The step sentence the run announced, then its card unless it is an intermediate step. */
type RawItem = ThreadItem | { kind: 'step'; id: string; text: string };

function runItems(run: ToolRunDTO): RawItem[] {
  const items: RawItem[] = [];
  const purpose = run.Purpose?.trim() ?? '';
  if (purpose !== '') {
    items.push({ kind: 'step', id: `thinking-${run.ID}`, text: purpose });
  }
  if (!run.HideCard) items.push({ kind: 'run', run });
  return items;
}

/** A message the user typed; tool results and the empty plumbing are not turns. */
function isUserText(message: ConsoleMessage): boolean {
  return message.Role === 'user' && messageText(message.Content).trim() !== '';
}

/**
 * Collects the turn's step sentences into one trace at the position of its first step.
 * The trace sits above the turn's card and answer; the raw step items disappear.
 */
function groupSteps(items: RawItem[]): ThreadItem[] {
  const result: ThreadItem[] = [];
  let steps: TraceStep[] = [];
  let insertAt = -1;
  let turn = '';
  const flush = () => {
    if (steps.length > 0) {
      const id = turn !== '' ? `trace-${turn}` : `trace-${steps[0].id}`;
      result.splice(insertAt, 0, { kind: 'trace', id, steps });
    }
    steps = [];
    insertAt = -1;
  };
  for (const item of items) {
    if (item.kind === 'message' && isUserText(item.message)) {
      flush();
      turn = item.message.ID;
    }
    if (item.kind === 'step') {
      if (steps.length === 0) insertAt = result.length;
      steps.push({ id: item.id, text: item.text });
      continue;
    }
    result.push(item);
  }
  flush();
  return result;
}

/**
 * Messages and tool runs in the order they happened. A run belongs to the assistant
 * message whose tool call it executed. That message is saved after the whole turn, so
 * its timestamp is later than the run's; matching the tool call id keeps the run in its
 * turn. Runs without a matching message (typed commands, the live card) still interleave
 * by time. Assistant messages that carry a tool call are narration: they are not items.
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

  const items: RawItem[] = [];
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
        items.push(...runItems(run));
        placed.add(run.ID);
        runIndex += 1;
      } else {
        break;
      }
    }
    // A tool call's announcing message is narration. The console shows the step sentence
    // and the card instead, so the message itself never becomes a transcript item.
    const toolTurn = message.Role === 'assistant' && toolCallIDs(message.Content).length > 0;
    if (!toolTurn) items.push({ kind: 'message', message });
    // The step sentence comes first; the card is the tool call it announced.
    for (const id of toolCallIDs(message.Content)) {
      for (const run of byToolCall.get(id) ?? []) {
        if (placed.has(run.ID)) continue;
        items.push(...runItems(run));
        placed.add(run.ID);
      }
    }
  }
  while (runIndex < sortedRuns.length) {
    const run = sortedRuns[runIndex];
    if (!placed.has(run.ID)) {
      items.push(...runItems(run));
      placed.add(run.ID);
    }
    runIndex += 1;
  }
  return groupSteps(items);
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
    if (item.kind === 'trace') {
      for (const step of item.steps) {
        items.push({ kind: 'message', id: step.id, text: step.text });
      }
      continue;
    }
    items.push({ kind: 'output', id: item.run.ID, text: runSearchText(item.run) });
  }
  return items;
}
