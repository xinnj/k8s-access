import type { ConsoleMessage, LogSearchDTO, MCPCallDTO, ToolRunDTO } from '../api';
import type { LiveAsk } from './liveAsk';
import type { LiveMCPCall, LiveWait } from './liveMCP';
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

/** The skill a user message pinned, stored on the user text block. */
export function messageSkill(content: unknown): string {
  const blocks = Array.isArray(content) ? content : [content];
  for (const block of blocks) {
    if (!block || typeof block !== 'object') continue;
    const record = block as Record<string, unknown>;
    const value = record.skill ?? record.Skill;
    if (typeof value === 'string' && value.trim() !== '') return value.trim();
  }
  return '';
}

export interface TraceStep {
  /** The run's step id (`thinking-<run id>`), used by search. */
  id: string;
  text: string;
}

/** One load_skill call shown in the transcript: live from the event, stored derived. */
export interface SkillLoad {
  toolCallID: string;
  name: string;
  file: string;
}

/** One MCP tool call shown in the transcript: stored row or live card. */
export interface MCPCallView {
  id: string;
  toolCallID: string;
  server: string;
  tool: string;
  arguments: string;
  status: string;
  isError: boolean;
  output: string;
  reason: string;
}

function mcpArgumentsText(value: unknown): string {
  if (typeof value === 'string') return value;
  if (value === null || value === undefined) return '';
  try {
    return JSON.stringify(value, null, 2) ?? '';
  } catch {
    return '';
  }
}

/** The transcript shape of a stored MCP call; object arguments render as pretty JSON. */
export function mcpCallFromDTO(dto: MCPCallDTO): MCPCallView {
  return {
    id: dto.id,
    toolCallID: dto.tool_call_id,
    server: dto.server,
    tool: dto.tool,
    arguments: mcpArgumentsText(dto.arguments),
    status: dto.status,
    isError: dto.is_error === true,
    output: dto.output,
    reason: dto.reason,
  };
}

/** The transcript shape of a live MCP call; arguments are already JSON text. */
export function liveMCPToView(call: LiveMCPCall): MCPCallView {
  return {
    id: call.id,
    toolCallID: call.toolCallID,
    server: call.server,
    tool: call.tool,
    arguments: call.arguments,
    status: call.status,
    isError: call.isError,
    output: call.output,
    reason: call.reason,
  };
}

export type ThreadItem =
  | { kind: 'message'; message: ConsoleMessage }
  | { kind: 'trace'; id: string; steps: TraceStep[] }
  | { kind: 'run'; run: ToolRunDTO }
  | { kind: 'log'; search: LogSearchDTO }
  | { kind: 'skill'; id: string; name: string; file: string }
  | { kind: 'mcp'; id: string; call: MCPCallView }
  | { kind: 'wait'; id: string; seconds: number; status: 'finished' | 'interrupted' }
  | {
      kind: 'ask';
      id: string;
      question: string;
      options: string[];
      answer: string;
      status: 'answered' | 'interrupted' | 'pending';
    };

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

/** One tool call in a message, with the purpose sentence and skill arguments. */
interface ToolCall {
  id: string;
  purpose: string;
  toolName: string;
  skillName: string;
  skillFile: string;
  /** ask_user arguments: the question and its optional short choices. */
  question: string;
  options: string[];
}

/** The parsed arguments of a stored tool call block, as an object when readable. */
function toolCallInput(record: Record<string, unknown>): Record<string, unknown> | null {
  let input: unknown = record.Input ?? record.input;
  if (typeof input === 'string') {
    try {
      input = JSON.parse(input) as unknown;
    } catch {
      return null;
    }
  }
  if (!input || typeof input !== 'object') return null;
  return input as Record<string, unknown>;
}

function toolCallPurpose(record: Record<string, unknown>): string {
  const input = toolCallInput(record);
  if (!input) return '';
  const purpose = input.purpose;
  return typeof purpose === 'string' ? purpose.trim() : '';
}

/** Tool calls in one message, in the order the model listed them. */
function toolCalls(content: unknown): ToolCall[] {
  if (!Array.isArray(content)) return [];
  const calls: ToolCall[] = [];
  for (const block of content) {
    if (!block || typeof block !== 'object') continue;
    const record = block as Record<string, unknown>;
    if (blockType(record) !== 'tool_call') continue;
    const id = String(record.ToolCallID ?? record.tool_call_id ?? '');
    if (id === '') continue;
    const input = toolCallInput(record);
    const rawName = input?.name;
    const rawFile = input?.file;
    const rawQuestion = input?.question;
    const rawOptions = input?.options;
    const options = Array.isArray(rawOptions)
      ? rawOptions
          .filter((option): option is string => typeof option === 'string')
          .map((option) => option.trim())
          .filter((option) => option !== '')
      : [];
    calls.push({
      id,
      purpose: toolCallPurpose(record),
      toolName: String(record.ToolName ?? record.tool_name ?? ''),
      skillName: typeof rawName === 'string' ? rawName.trim() : '',
      skillFile: typeof rawFile === 'string' ? rawFile.trim() : '',
      question: typeof rawQuestion === 'string' ? rawQuestion.trim() : '',
      options,
    });
  }
  return calls;
}

/** Whether each tool call's stored tool_result is an error. Missing results are absent. */
function toolResultErrors(messages: ConsoleMessage[]): Map<string, boolean> {
  const states = new Map<string, boolean>();
  for (const message of messages) {
    if (!Array.isArray(message.Content)) continue;
    for (const block of message.Content) {
      if (!block || typeof block !== 'object') continue;
      const record = block as Record<string, unknown>;
      if (blockType(record) !== 'tool_result') continue;
      const id = String(record.ToolCallID ?? record.tool_call_id ?? '');
      if (id === '') continue;
      const isError = record.IsError === true || record.is_error === true;
      states.set(id, isError || (states.get(id) ?? false));
    }
  }
  return states;
}

interface ToolResultInfo {
  text: string;
  isError: boolean;
}

/** The stored tool_result text and error flag by tool call id. */
function toolResultInfo(messages: ConsoleMessage[]): Map<string, ToolResultInfo> {
  const results = new Map<string, ToolResultInfo>();
  for (const message of messages) {
    if (!Array.isArray(message.Content)) continue;
    for (const block of message.Content) {
      if (!block || typeof block !== 'object') continue;
      const record = block as Record<string, unknown>;
      if (blockType(record) !== 'tool_result') continue;
      const id = String(record.ToolCallID ?? record.tool_call_id ?? '');
      if (id === '') continue;
      const text = String(record.Text ?? record.text ?? '');
      const isError = record.IsError === true || record.is_error === true;
      const previous = results.get(id);
      results.set(id, {
        text: text !== '' ? text : previous?.text ?? '',
        isError: isError || (previous?.isError ?? false),
      });
    }
  }
  return results;
}

/** The wait line a stored wait tool call and its result produce; none without a result. */
function storedWaitLine(
  callID: string,
  result: ToolResultInfo | undefined,
): ThreadItem | null {
  if (!result) return null;
  const text = result.text.trim();
  const match = /^waited (\d+) seconds$/.exec(text);
  if (!result.isError && match) {
    return { kind: 'wait', id: `wait-${callID}`, seconds: Number(match[1]), status: 'finished' };
  }
  return { kind: 'wait', id: `wait-${callID}`, seconds: 0, status: 'interrupted' };
}

/** The ask item a stored ask_user tool call and its result produce; none without a result. */
function storedAskItem(
  call: ToolCall,
  result: ToolResultInfo | undefined,
): ThreadItem | null {
  if (result === undefined || call.question === '') return null;
  const text = result.text.trim();
  const prefix = 'user answered: ';
  if (!result.isError && text.startsWith(prefix)) {
    return {
      kind: 'ask',
      id: `ask-${call.id}`,
      question: call.question,
      options: call.options,
      answer: text.slice(prefix.length),
      status: 'answered',
    };
  }
  return {
    kind: 'ask',
    id: `ask-${call.id}`,
    question: call.question,
    options: call.options,
    answer: '',
    status: 'interrupted',
  };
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

/** The log search is its own item; a command's HideCard decision never applies to it.
 * Its step sentence comes from the live event while it streams, and from the tool call
 * that announced it after a reload (the stored row has no purpose column). */
function logItems(search: LogSearchDTO, purpose: string): RawItem[] {
  const items: RawItem[] = [];
  const text = (search.Purpose?.trim() || purpose).trim();
  if (text !== '') {
    items.push({ kind: 'step', id: `thinking-${search.id}`, text });
  }
  items.push({ kind: 'log', search });
  return items;
}

/** A message the user typed; tool results and the empty plumbing are not turns. */
function isUserText(message: ConsoleMessage): boolean {
  return message.Role === 'user' && messageText(message.Content).trim() !== '';
}

/**
 * Only the last log search of a user turn keeps its card. Earlier searches are steps
 * toward the answer: their purpose sentences stay in the trace, but their cards would
 * repeat results the model already read. This mirrors the command cards, where only
 * the turn's final display command keeps a card.
 */
function hideEarlierLogCards(items: RawItem[]): RawItem[] {
  const last = new Map<string, string>();
  let turn = '';
  for (const item of items) {
    if (item.kind === 'message' && isUserText(item.message)) {
      turn = item.message.ID;
    } else if (item.kind === 'log') {
      last.set(turn, item.search.id);
    }
  }

  let current = '';
  return items.filter((item) => {
    if (item.kind === 'message' && isUserText(item.message)) {
      current = item.message.ID;
      return true;
    }
    if (item.kind === 'log') return last.get(current) === item.search.id;
    return true;
  });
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
 * Messages, tool runs and log searches in the order they happened. A run or a log
 * search belongs to the assistant message whose tool call it executed or answered.
 * That message is saved after the whole turn, so its timestamp is later than the run's;
 * matching the tool call id keeps the card in its turn and in tool-call order. Runs and
 * log searches without a matching message (typed commands, the live cards) still
 * interleave by time. Assistant messages that carry a tool call are narration: they are
 * not items. A log card is never hidden by `visibleRuns`: it is a search result, not a
 * command step. Only the last log card of each user turn is rendered; earlier searches
 * keep their step sentences in the trace.
 */
export function transcriptItems(
  messages: ConsoleMessage[],
  toolRuns: ToolRunDTO[],
  logSearches: LogSearchDTO[] = [],
  liveSkills: SkillLoad[] = [],
  mcpCalls: MCPCallDTO[] = [],
  liveMCP: LiveMCPCall[] = [],
  liveWaits: LiveWait[] = [],
  liveAsks: LiveAsk[] = [],
): ThreadItem[] {
  const sortedMessages = [...messages].sort((left, right) => left.Seq - right.Seq);
  const resultErrors = toolResultErrors(sortedMessages);
  const results = toolResultInfo(sortedMessages);
  // A denied run was canceled at the confirmation card and never executed. The row stays
  // in the database for history, but a card here would read as if the command ran.
  const sortedRuns = toolRuns
    .filter((run) => run.Status !== 'denied')
    .sort((left, right) => createdAt(left.CreatedAt) - createdAt(right.CreatedAt));
  const sortedLogs = [...logSearches].sort(
    (left, right) => createdAt(left.created_at) - createdAt(right.created_at),
  );
  const sortedMCP = [...mcpCalls].sort(
    (left, right) => createdAt(left.created_at) - createdAt(right.created_at),
  );

  const byToolCall = new Map<string, ToolRunDTO[]>();
  for (const run of sortedRuns) {
    if (!run.ToolCallID) continue;
    const runs = byToolCall.get(run.ToolCallID);
    if (runs) runs.push(run);
    else byToolCall.set(run.ToolCallID, [run]);
  }
  const logsByToolCall = new Map<string, LogSearchDTO[]>();
  for (const search of sortedLogs) {
    if (!search.tool_call_id) continue;
    const searches = logsByToolCall.get(search.tool_call_id);
    if (searches) searches.push(search);
    else logsByToolCall.set(search.tool_call_id, [search]);
  }
  const mcpByToolCall = new Map<string, MCPCallDTO[]>();
  for (const call of sortedMCP) {
    if (!call.tool_call_id) continue;
    const calls = mcpByToolCall.get(call.tool_call_id);
    if (calls) calls.push(call);
    else mcpByToolCall.set(call.tool_call_id, [call]);
  }
  const groupedRuns = new Set<string>();
  const groupedLogs = new Set<string>();
  // A live skill or wait stays in state until finishRun clears it; by then the reloaded
  // transcript may already contain its stored copy, so skip the duplicate.
  const storedSkillIDs = new Set<string>();
  const storedWaitIDs = new Set<string>();
  const storedAskIDs = new Set<string>();
  const groupedMCP = new Set<string>();
  for (const message of sortedMessages) {
    for (const call of toolCalls(message.Content)) {
      for (const run of byToolCall.get(call.id) ?? []) groupedRuns.add(run.ID);
      for (const search of logsByToolCall.get(call.id) ?? []) groupedLogs.add(search.id);
      for (const mcp of mcpByToolCall.get(call.id) ?? []) groupedMCP.add(mcp.id);
    }
  }

  // The unclaimed cards form one time-ordered stream, so a log search or an MCP call can
  // sit between two commands rather than in a separate pass after them.
  type Card =
    | { kind: 'run'; run: ToolRunDTO }
    | { kind: 'log'; search: LogSearchDTO }
    | { kind: 'mcp'; call: MCPCallDTO };
  const cardTime = (card: Card): number => {
    if (card.kind === 'run') return createdAt(card.run.CreatedAt);
    if (card.kind === 'log') return createdAt(card.search.created_at);
    return createdAt(card.call.created_at);
  };
  const cardItems = (card: Card): RawItem[] => {
    if (card.kind === 'run') return runItems(card.run);
    if (card.kind === 'log') return logItems(card.search, '');
    return [{ kind: 'mcp', id: card.call.id, call: mcpCallFromDTO(card.call) }];
  };
  const cards: Card[] = [];
  for (const run of sortedRuns) {
    if (!groupedRuns.has(run.ID)) cards.push({ kind: 'run', run });
  }
  for (const search of sortedLogs) {
    if (!groupedLogs.has(search.id)) cards.push({ kind: 'log', search });
  }
  for (const call of sortedMCP) {
    if (!groupedMCP.has(call.id)) cards.push({ kind: 'mcp', call });
  }
  cards.sort((left, right) => cardTime(left) - cardTime(right));

  const items: RawItem[] = [];
  const placedRuns = new Set<string>();
  const placedLogs = new Set<string>();
  const placedMCP = new Set<string>();
  let cardIndex = 0;
  for (const message of sortedMessages) {
    while (cardIndex < cards.length) {
      const card = cards[cardIndex];
      // A grouped card is placed after the message that announced it, not by time.
      if (cardTime(card) >= createdAt(message.CreatedAt)) break;
      items.push(...cardItems(card));
      cardIndex += 1;
    }
    // A tool call's announcing message is narration. The console shows the step sentence
    // and the card instead, so the message itself never becomes a transcript item.
    const announced = toolCalls(message.Content);
    const toolTurn = message.Role === 'assistant' && announced.length > 0;
    if (!toolTurn) items.push({ kind: 'message', message });
    // The step sentence comes first; the card is the tool call it announced. Within one
    // message, cards follow the order the model listed the calls.
    for (const call of announced) {
      for (const run of byToolCall.get(call.id) ?? []) {
        if (placedRuns.has(run.ID)) continue;
        items.push(...runItems(run));
        placedRuns.add(run.ID);
      }
      for (const search of logsByToolCall.get(call.id) ?? []) {
        if (placedLogs.has(search.id)) continue;
        items.push(...logItems(search, call.purpose));
        placedLogs.add(search.id);
      }
      for (const mcp of mcpByToolCall.get(call.id) ?? []) {
        if (placedMCP.has(mcp.id)) continue;
        items.push({ kind: 'mcp', id: mcp.id, call: mcpCallFromDTO(mcp) });
        placedMCP.add(mcp.id);
      }
      if (call.toolName === 'wait') {
        const line = storedWaitLine(call.id, results.get(call.id));
        if (line) {
          items.push(line);
          storedWaitIDs.add(call.id);
        }
      }
      if (call.toolName === 'ask_user') {
        const item = storedAskItem(call, results.get(call.id));
        if (item) {
          items.push(item);
          storedAskIDs.add(call.id);
        }
      }
      if (call.toolName === 'load_skill' && call.skillName !== '') {
        if (resultErrors.get(call.id) === false) {
          items.push({
            kind: 'skill',
            id: `skill-${call.id}`,
            name: call.skillName,
            file: call.skillFile,
          });
          storedSkillIDs.add(call.id);
        }
      }
    }
  }
  while (cardIndex < cards.length) {
    items.push(...cardItems(cards[cardIndex]));
    cardIndex += 1;
  }
  for (const live of liveSkills) {
    if (live.name.trim() === '') continue;
    if (storedSkillIDs.has(live.toolCallID)) continue;
    items.push({
      kind: 'skill',
      id: `live-skill-${live.toolCallID}`,
      name: live.name,
      file: live.file,
    });
  }
  const storedMCPIds = new Set(mcpCalls.map((call) => call.id));
  for (const live of liveMCP) {
    if (storedMCPIds.has(live.id)) continue;
    items.push({ kind: 'mcp', id: live.id, call: liveMCPToView(live) });
  }
  for (const wait of liveWaits) {
    if (storedWaitIDs.has(wait.toolCallID)) continue;
    items.push({
      kind: 'wait',
      id: `live-wait-${wait.toolCallID}`,
      seconds: wait.seconds,
      status: wait.status,
    });
  }
  for (const live of liveAsks) {
    if (storedAskIDs.has(live.toolCallID)) continue;
    items.push({
      kind: 'ask',
      id: `live-ask-${live.toolCallID}`,
      question: live.question,
      options: live.options,
      answer: live.answer,
      status: live.status,
    });
  }
  return groupSteps(hideEarlierLogCards(items));
}

/** The text a tool run contributes to search: its command, and its output unless the
 * output is withheld (a match count must not leak secret text). */
export function runSearchText(run: ToolRunDTO): string {
  return run.Sensitive ? run.Command : `${run.Command}\n${run.Output}`;
}

/** The text a log search contributes to search: the card's summary and its lines. */
export function logSearchText(search: LogSearchDTO): string {
  return `${search.summary}\n${search.output}`;
}

/** The text an MCP call card contributes to search: server, tool, arguments and output. */
export function mcpCallText(call: MCPCallView): string {
  return `${call.server}\n${call.tool}\n${call.arguments}\n${call.output}`;
}

/** The searchable items in the same order they appear in the transcript. */
export function transcriptSearchItems(
  messages: ConsoleMessage[],
  toolRuns: ToolRunDTO[],
  logSearches: LogSearchDTO[] = [],
  liveSkills: SkillLoad[] = [],
  mcpCalls: MCPCallDTO[] = [],
  liveMCP: LiveMCPCall[] = [],
  liveWaits: LiveWait[] = [],
  liveAsks: LiveAsk[] = [],
): SearchItem[] {
  const items: SearchItem[] = [];
  for (const item of transcriptItems(
    messages,
    toolRuns,
    logSearches,
    liveSkills,
    mcpCalls,
    liveMCP,
    liveWaits,
    liveAsks,
  )) {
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
    if (item.kind === 'log') {
      items.push({ kind: 'output', id: item.search.id, text: logSearchText(item.search) });
      continue;
    }
    if (item.kind === 'skill' || item.kind === 'wait') continue;
    if (item.kind === 'ask') {
      const text = `${item.question}\n${item.options.join('\n')}\n${item.answer}`;
      items.push({ kind: 'output', id: item.id, text });
      continue;
    }
    if (item.kind === 'mcp') {
      items.push({ kind: 'output', id: item.call.id, text: mcpCallText(item.call) });
      continue;
    }
    items.push({ kind: 'output', id: item.run.ID, text: runSearchText(item.run) });
  }
  return items;
}
