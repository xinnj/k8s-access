import type { ToolRunDTO } from '../api';
import type { ConsoleEvent } from './sse';

/** Everything the console draws for a command that is still streaming. */
export interface LiveRun {
  id: string;
  command: string;
  classification: string;
  initiator: string;
  /** The model's one-sentence description; empty for a typed command. */
  purpose: string;
  output: string;
}

/** The live buffer keeps the newest tail so a noisy follow cannot grow without bound. */
export const LIVE_OUTPUT_MAX = 256 * 1024;

/**
 * Folds one stream event into the live run. `command_started` opens it, every
 * `output_chunk` grows it, and any terminal event closes it; the transcript reload that
 * follows shows the stored row instead.
 */
export function applyLiveEvent(current: LiveRun | null, event: ConsoleEvent): LiveRun | null {
  switch (event.type) {
    case 'command_started':
      if (!event.tool_run_id) return current;
      return {
        id: event.tool_run_id,
        command: event.command ?? '',
        classification: event.classification ?? '',
        initiator: event.initiator ?? 'user',
        purpose: event.purpose ?? '',
        output: '',
      };
    case 'output_chunk': {
      const data = event.data ?? '';
      if (!current || data === '') return current;
      let output = current.output + data;
      if (output.length > LIVE_OUTPUT_MAX) {
        output = output.slice(output.length - LIVE_OUTPUT_MAX);
      }
      return { ...current, output };
    }
    case 'output_reset':
      // A retried attempt starts clean; what the failed attempt streamed must go.
      return current && current.output !== '' ? { ...current, output: '' } : current;
    case 'command_finished':
    case 'command_denied':
    case 'run_finished':
    case 'error':
      return current ? null : current;
    default:
      return current;
  }
}

/** The tool-run shape CommandCard renders for the live row. */
export function liveRunDTO(run: LiveRun): ToolRunDTO {
  const lines = run.output === '' ? 0 : run.output.split('\n').length;
  return {
    ID: run.id,
    Command: run.command,
    Classification: run.classification === 'mutation' ? 'mutation' : 'read_only',
    Mode: 'display',
    Initiator: run.initiator === 'assistant' ? 'assistant' : 'user',
    Purpose: run.purpose,
    Status: 'running',
    Sensitive: false,
    Output: run.output,
    OutputBytes: run.output.length,
    OutputLines: lines,
    CreatedAt: new Date().toISOString(),
  };
}
