import type { LogSearchDTO } from '../api';
import type { ConsoleEvent } from './sse';

/** Everything the console draws for a log search that is still streaming. */
export interface LiveLogSearch {
  /** The stored assistant_log_searches row the started event announced. */
  id: string;
  /** The model's tool call this search answers; the stored row replaces the card by it. */
  toolCallID: string;
  /** The model's one-sentence description, shown above the card while it streams. */
  purpose: string;
  summary: string;
  status: 'running' | 'finished' | 'failed' | 'interrupted';
  /** Total matches. The server omits a zero total from the event, so 0 is a real count,
   * never an unknown one. */
  totalHits: number;
  truncated: boolean;
  /** The server-capped formatted result, sent with the finished event. */
  output: string;
}

/** A missing status on the finished event is the normal successful end. */
function finishedStatus(status: string | undefined): LiveLogSearch['status'] {
  if (status === 'failed' || status === 'interrupted') return status;
  return 'finished';
}

/** The live search a finished event completes: by stored row id first, then by the
 * model's tool call, because a reconnect can replay the started event before the id. */
function matchingIndex(searches: LiveLogSearch[], event: ConsoleEvent): number {
  const id = event.log_search_id ?? '';
  if (id !== '') {
    const byID = searches.findIndex((search) => search.id === id);
    if (byID !== -1) return byID;
  }
  const toolCallID = event.tool_call_id ?? '';
  if (toolCallID !== '') {
    return searches.findIndex((search) => search.toolCallID === toolCallID);
  }
  return -1;
}

/**
 * Folds one stream event into the live log searches. `log_search_started` opens a card
 * and `log_search_finished` completes the matching one; a turn that ends first marks
 * every still-running search interrupted. Each card stays until the transcript reload
 * replaces it with the stored row, so a finished card stays visible while the turn
 * continues with more searches (design §9.5).
 */
export function applyLogSearchEvent(
  current: LiveLogSearch[],
  event: ConsoleEvent,
): LiveLogSearch[] {
  switch (event.type) {
    case 'log_search_started': {
      if (!event.log_search_id) return current;
      const next: LiveLogSearch = {
        id: event.log_search_id,
        toolCallID: event.tool_call_id ?? '',
        purpose: event.purpose ?? '',
        summary: event.summary ?? '',
        status: 'running',
        totalHits: 0,
        truncated: false,
        output: '',
      };
      // A replay after a reconnect repeats the started event; replace that row in
      // place instead of adding a duplicate card.
      const existing = current.findIndex((search) => search.id === next.id);
      if (existing === -1) return [...current, next];
      return current.map((search, index) => (index === existing ? next : search));
    }
    case 'log_search_finished': {
      const index = matchingIndex(current, event);
      if (index === -1) return current;
      return current.map((search, position) =>
        position === index
          ? {
              ...search,
              status: finishedStatus(event.status),
              summary: event.summary ?? search.summary,
              totalHits: event.total_hits ?? 0,
              truncated: event.truncated === true,
              output: event.output ?? '',
            }
          : search,
      );
    }
    case 'run_finished':
    case 'error': {
      // The turn ended without a finished event (a Stop, a disconnect): running cards
      // stop claiming a search that is no longer coming, but stay for the reload.
      let interrupted = false;
      const next = current.map((search) => {
        if (search.status !== 'running') return search;
        interrupted = true;
        return { ...search, status: 'interrupted' as const };
      });
      return interrupted ? next : current;
    }
    default:
      return current;
  }
}

/** The log-search shape the transcript's log card renders for a live row. */
export function liveLogSearchDTO(search: LiveLogSearch): LogSearchDTO {
  return {
    id: search.id,
    tool_call_id: search.toolCallID,
    // The events carry the formatted result, not the structured query; the stored row
    // replaces this live card once the transcript reloads.
    query: {},
    summary: search.summary,
    // UI-only: the stored row has no purpose column, so the live event carries the
    // step sentence until the reload reads it from the announcing tool call.
    Purpose: search.purpose,
    mode: 'sample',
    status: search.status,
    total_hits: search.totalHits,
    returned_hits: null,
    truncated: search.truncated,
    output: search.output,
    created_at: new Date().toISOString(),
    finished_at: null,
  };
}

/**
 * The log searches the transcript draws while a stream is open. A stored row for the
 * same tool call is authoritative once a reload fetched it; until then the live cards
 * are appended in stream order so every search stays visible.
 */
export function mergeLiveLogSearch(
  searches: LogSearchDTO[],
  live: LiveLogSearch[],
): LogSearchDTO[] {
  if (live.length === 0) return searches;
  // Without a tool call id there is nothing to match a stored row against; the live
  // card cannot claim one.
  const storedCalls = new Set(
    searches.map((search) => search.tool_call_id).filter((id) => id !== ''),
  );
  const appended = live
    .filter((search) => search.toolCallID === '' || !storedCalls.has(search.toolCallID))
    .map(liveLogSearchDTO);
  return appended.length === 0 ? searches : [...searches, ...appended];
}
