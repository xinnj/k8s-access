import type { ConsoleEvent } from './sse';

/** The live thinking panel's state. `null` means the panel is closed. */
export interface ThinkingState {
  /** The model's progress sentences, oldest first. */
  lines: string[];
}

/** Opens the panel for one model turn. */
export function startThinking(): ThinkingState {
  return { lines: [] };
}

/**
 * Appends one purpose line while the panel is open. A closed panel (null, e.g. after
 * Stop) stays closed, and a blank purpose is ignored.
 */
export function addThinkingLine(
  state: ThinkingState | null,
  purpose: string,
): ThinkingState | null {
  const line = purpose.trim();
  if (!state || line === '') return state;
  return { lines: [...state.lines, line] };
}

/**
 * Folds one stream event into the panel. The final follow command closes it so its
 * normal card is visible; the end of the turn and an error close it too.
 */
export function nextThinking(
  state: ThinkingState | null,
  event: ConsoleEvent,
): ThinkingState | null {
  switch (event.type) {
    case 'command_started':
      if (event.follow) return null;
      return addThinkingLine(state, event.purpose ?? '');
    case 'confirmation_required':
      // The confirmation is interactive; a centered panel must not cover it.
      return null;
    case 'run_finished':
    case 'error':
      return null;
    default:
      return state;
  }
}
