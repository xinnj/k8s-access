import type { ConsoleEvent } from './sse';

/** Everything the console draws for an MCP tool call that is still streaming. */
export interface LiveMCPCall {
  id: string;
  toolCallID: string;
  server: string;
  tool: string;
  /** The model's arguments JSON text, as emitted on the event. */
  arguments: string;
  status:
    | 'awaiting_confirmation'
    | 'running'
    | 'finished'
    | 'failed'
    | 'denied'
    | 'interrupted';
  isError: boolean;
  output: string;
  reason: string;
}

/** One `wait` tool call finished during the running turn. */
export interface LiveWait {
  toolCallID: string;
  seconds: number;
  status: 'finished' | 'interrupted';
}

function finishedStatus(status: string | undefined): LiveMCPCall['status'] {
  if (status === 'failed' || status === 'denied' || status === 'interrupted') return status;
  return 'finished';
}

function upsertCall(calls: LiveMCPCall[], next: LiveMCPCall): LiveMCPCall[] {
  const index = calls.findIndex((call) => call.id === next.id);
  if (index === -1) return [...calls, next];
  return calls.map((call, position) => (position === index ? next : call));
}

/**
 * Folds one stream event into the live MCP calls. A confirmation or started event opens
 * (or updates) a card by its stored call id and a finished event completes it; any other
 * event returns the same array reference so unrelated events cause no re-render.
 */
export function applyMCPEvent(calls: LiveMCPCall[], event: ConsoleEvent): LiveMCPCall[] {
  switch (event.type) {
    case 'mcp_confirmation_required': {
      const id = event.mcp_call_id ?? '';
      if (id === '') return calls;
      const existing = calls.find((call) => call.id === id);
      return upsertCall(calls, {
        id,
        toolCallID: event.tool_call_id || existing?.toolCallID || '',
        server: event.server ?? existing?.server ?? '',
        tool: event.tool ?? existing?.tool ?? '',
        arguments: event.arguments ?? existing?.arguments ?? '',
        status: 'awaiting_confirmation',
        isError: false,
        output: '',
        reason: '',
      });
    }
    case 'mcp_call_started': {
      const id = event.mcp_call_id ?? '';
      if (id === '') return calls;
      const existing = calls.find((call) => call.id === id);
      return upsertCall(calls, {
        id,
        toolCallID: event.tool_call_id || existing?.toolCallID || '',
        server: event.server ?? existing?.server ?? '',
        tool: event.tool ?? existing?.tool ?? '',
        arguments: event.arguments ?? existing?.arguments ?? '',
        status: 'running',
        isError: false,
        output: '',
        reason: '',
      });
    }
    case 'mcp_call_finished': {
      const id = event.mcp_call_id ?? '';
      if (id === '') return calls;
      const existing = calls.find((call) => call.id === id);
      return upsertCall(calls, {
        id,
        toolCallID: event.tool_call_id || existing?.toolCallID || '',
        server: event.server ?? existing?.server ?? '',
        tool: event.tool ?? existing?.tool ?? '',
        arguments: event.arguments ?? existing?.arguments ?? '',
        status: finishedStatus(event.status),
        isError: event.is_error === true,
        output: event.output ?? '',
        reason: event.reason ?? '',
      });
    }
    default:
      return calls;
  }
}

/**
 * Folds one stream event into the live wait lines. `wait_finished` upserts by tool call
 * id; a missing `seconds` (omitted by the server when zero) counts as 0.
 */
export function applyWaitEvent(waits: LiveWait[], event: ConsoleEvent): LiveWait[] {
  if (event.type !== 'wait_finished') return waits;
  const toolCallID = event.tool_call_id ?? '';
  if (toolCallID === '') return waits;
  const next: LiveWait = {
    toolCallID,
    seconds: event.seconds ?? 0,
    status: event.status === 'interrupted' ? 'interrupted' : 'finished',
  };
  const index = waits.findIndex((wait) => wait.toolCallID === toolCallID);
  if (index === -1) return [...waits, next];
  return waits.map((wait, position) => (position === index ? next : wait));
}
