import type { Messages } from '../i18n/messages/en';

/** Initials for a user avatar: "Maya Chen" becomes "MC", an email becomes "MA". */
export function initialsOf(name: string | undefined, email: string | undefined): string {
  const source = (name || email || '').trim();
  if (!source) return '?';
  const parts = source.split(/\s+/).filter(Boolean);
  if (parts.length >= 2) {
    return (parts[0][0] + parts[parts.length - 1][0]).toUpperCase();
  }
  return source.slice(0, 2).toUpperCase();
}

/** Human duration from milliseconds: 2900 -> "2.9 s", 950 -> "0.95 s". */
export function formatDuration(ms: number): string {
  if (!Number.isFinite(ms) || ms <= 0) return '0 s';
  if (ms < 1000) return `${ms} ms`;
  return `${(ms / 1000).toFixed(1)} s`;
}

export interface CaptureRoleBlock {
  type?: string;
  text?: string;
  tool_call_id?: string;
  tool_name?: string;
  input?: unknown;
  is_error?: boolean;
}

export interface CaptureMessage {
  role?: string;
  content?: CaptureRoleBlock[];
}

export interface CaptureTool {
  name?: string;
  description?: string;
  input_schema?: unknown;
}

export interface CaptureRequest {
  version?: number;
  system?: string;
  messages?: CaptureMessage[];
  tools?: CaptureTool[];
  max_tokens?: number;
}

export interface CaptureResponse {
  version?: number;
  content?: CaptureRoleBlock[];
  stop_reason?: string;
}

/** A tool-result-only user message is shown as a "tool result" row. */
export function groupRole(message: CaptureMessage): {
  role: 'user' | 'assistant' | 'tool';
  sentAsUserMessage: boolean;
} {
  const blocks = message.content ?? [];
  const onlyToolResults =
    blocks.length > 0 && blocks.every((block) => block.type === 'tool_result');
  if (onlyToolResults) return { role: 'tool', sentAsUserMessage: true };
  if (message.role === 'assistant') return { role: 'assistant', sentAsUserMessage: false };
  return { role: 'user', sentAsUserMessage: false };
}

/**
 * Short step label for the call list: a call that failed, one with a tool call, or a
 * final answer. Mirrors the mockup wording.
 */
export function stepKind(
  step: { error?: string; result?: string },
  response: CaptureResponse | null | undefined,
  t: Messages,
): string {
  if (step.error) return t.assistantDebug.kindFailed;
  if (step.result === 'tool_call') return t.assistantDebug.kindToolCall;
  if (step.result === 'answer') return t.assistantDebug.kindFinalAnswer;
  const blocks = response?.content ?? [];
  if (blocks.some((block) => block.type === 'tool_call')) return t.assistantDebug.kindToolCall;
  return t.assistantDebug.kindFinalAnswer;
}

/** Formats a JSON value for the raw view; JSON.parse failures are returned as text. */
export function prettyJSON(value: unknown): string {
  if (value === undefined) return '';
  if (typeof value === 'string') return value;
  try {
    return JSON.stringify(value, null, 2);
  } catch {
    return String(value);
  }
}

/** Raw text of a tool input: a string stays raw, anything else is pretty JSON. */
export function toolInputText(input: unknown): string {
  if (typeof input === 'string') return input;
  return prettyJSON(input ?? {});
}
