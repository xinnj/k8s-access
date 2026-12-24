// Reader for the portal's server-sent-event stream. EventSource cannot POST, and the
// stream *is* the response to POST /messages, so the run is read from a fetch body.

export type ConsoleEvent = {
  type: string;
  seq?: number;
  text?: string;
  tool_run_id?: string;
  conversation_id?: string;
  command?: string;
  kind?: string;
  reason?: string;
  stream?: 'stdout' | 'stderr';
  data?: string;
  exit_code?: number;
  /** command_started carries these so the live card needs no stored row yet. */
  classification?: 'read_only' | 'mutation';
  initiator?: 'user' | 'assistant';
  /** The step sentence shown in the conversation before this command. */
  purpose?: string;
  /** true when this command is an intermediate step whose output goes to the model. */
  read_output?: boolean;
  /** true for a display-only follow (-f, -w); the only live card a model turn draws. */
  follow?: boolean;
  /** The model's tool call a log search answers, and the stored search row it created. */
  tool_call_id?: string;
  log_search_id?: string;
  /** The log-search card fields. `total_hits` is omitted for a zero count. */
  summary?: string;
  total_hits?: number;
  truncated?: boolean;
  status?: string;
  /** The server-capped formatted result, sent with `log_search_finished`. */
  output?: string;
  /** The skill name and supporting file path on `skill_loaded`. */
  skill?: string;
  skill_file?: string;
  /** The MCP call id, server, original tool name and arguments JSON text. */
  mcp_call_id?: string;
  server?: string;
  tool?: string;
  arguments?: string;
  /** `mcp_call_finished` reports whether the tool result was an error. */
  is_error?: boolean;
  /** `wait_finished` elapsed seconds; omitted when zero. */
  seconds?: number;
  /** `question_required` carries the model's question and its optional choices. */
  question?: string;
  options?: string[];
  /** `question_answered` carries the user's answer. */
  answer?: string;
};

/**
 * Splits a partial SSE buffer into complete `data:` payloads plus the unconsumed tail.
 * A network chunk can end in the middle of an event, so the tail must be kept and
 * prepended to the next chunk. The portal writes `id: N\ndata: {...}\n\n`; `id:` lines
 * are ignored because the sequence number is already in the JSON body.
 */
export function parseSSEChunk(buffer: string): { events: string[]; rest: string } {
  const parts = buffer.split('\n\n');
  const rest = parts.pop() ?? '';
  const events: string[] = [];
  for (const block of parts) {
    const data = block
      .split('\n')
      .filter((line) => line.startsWith('data: '))
      .map((line) => line.slice('data: '.length))
      .join('\n');
    if (data !== '') {
      events.push(data);
    }
  }
  return { events, rest };
}

function csrfToken(): string {
  const match = document.cookie
    .split('; ')
    .find((value) => value.startsWith('k8s_access_csrf='));
  return match ? decodeURIComponent(match.split('=').slice(1).join('=')) : '';
}

/** The server's answer when it did not start the run: a new-conversation suggestion. */
export interface StreamResult {
  suggestNewConversation: boolean;
}

/**
 * Reads a `{"suggest_new_conversation": true}` JSON body. A malformed body means no
 * suggestion: the caller must never be blocked by a bad response.
 */
export function parseSuggestionBody(text: string): boolean {
  try {
    const parsed = JSON.parse(text) as { suggest_new_conversation?: boolean };
    return parsed?.suggest_new_conversation === true;
  } catch {
    return false;
  }
}

/**
 * POSTs `body` to `path` and delivers each streamed event to `onEvent` as it arrives.
 * A JSON response is the server's new-conversation suggestion instead of a stream.
 * Throws when the response is not 200; the body's `error` field is used when present.
 */
export async function streamAssistant(
  basePath: string,
  path: string,
  body: unknown,
  onEvent: (event: ConsoleEvent) => void,
  signal: AbortSignal,
  errors: { requestFailed: string; noStream: string } = {
    requestFailed: 'request failed',
    noStream: 'the server returned no stream',
  },
): Promise<StreamResult> {
  const headers: Record<string, string> = { 'Content-Type': 'application/json' };
  const token = csrfToken();
  if (token) {
    headers['X-CSRF-Token'] = token;
  }
  const response = await fetch(`${basePath}${path}`, {
    method: 'POST',
    headers,
    credentials: 'same-origin',
    body: JSON.stringify(body),
    signal,
  });
  if (!response.ok) {
    let message = response.statusText || errors.requestFailed;
    try {
      const parsed = (await response.json()) as { error?: string };
      if (parsed?.error) message = parsed.error;
    } catch {
      // Keep the status text.
    }
    throw new Error(message);
  }
  const contentType = response.headers.get('content-type') ?? '';
  if (contentType.includes('application/json')) {
    return { suggestNewConversation: parseSuggestionBody(await response.text()) };
  }
  if (!response.body) {
    throw new Error(errors.noStream);
  }
  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  let buffer = '';
  for (;;) {
    const { value, done } = await reader.read();
    if (done) break;
    buffer += decoder.decode(value, { stream: true });
    const parsed = parseSSEChunk(buffer);
    buffer = parsed.rest;
    for (const payload of parsed.events) {
      let event: ConsoleEvent;
      try {
        event = JSON.parse(payload) as ConsoleEvent;
      } catch {
        continue;
      }
      onEvent(event);
    }
  }
  return { suggestNewConversation: false };
}
