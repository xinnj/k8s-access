import type { ToolRunDTO } from '../api';
import type { ConsoleEvent } from './sse';

/** Everything the console draws for a command that is still streaming. */
export interface LiveRun {
  id: string;
  command: string;
  classification: string;
  initiator: string;
  /** The model's step sentence; empty for a typed command. */
  purpose: string;
  /** An intermediate step: its output goes to the model, so it has no card. */
  readOutput: boolean;
  /** A display-only follow (-f, -w). Only a follow draws a live card on a model turn. */
  follow: boolean;
  output: string;
  /** The command ended while the turn is still running. The card stays on screen until
   * the reloaded transcript replaces it, so it never blinks out at command_finished. */
  finished: boolean;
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
        readOutput: event.read_output === true,
        follow: event.follow === true,
        output: '',
        finished: false,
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
      // Keep the run until the turn ends. Clearing it here drops the card (and an
      // intermediate step's sentence) until the transcript reload lands, which is the
      // flashing a multi-step turn showed. `finished` stops the composer's running phase.
      return current ? { ...current, finished: true } : current;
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
    Mode: run.readOutput ? 'analysis' : 'display',
    Initiator: run.initiator === 'assistant' ? 'assistant' : 'user',
    Purpose: run.purpose,
    // A model step is intermediate; the conversation shows its sentence but no card.
    // A non-follow display command may still turn out to be a step, so its card waits
    // for the stored row. Only a follow is certain to be the visible result.
    HideCard: run.initiator === 'assistant' && (run.readOutput || !run.follow),
    Status: 'running',
    Sensitive: false,
    Output: run.output,
    OutputBytes: run.output.length,
    OutputLines: lines,
    CreatedAt: new Date().toISOString(),
  };
}

/**
 * The runs the transcript draws while a stream is open. The live card carries the output
 * buffer and replaces its stored row, which a reload can fetch mid-run. The stored rows
 * win once the command has finished, so the card changes in place instead of disappearing
 * while the transcript reloads.
 */
export function mergeLiveRun(
  runs: ToolRunDTO[],
  live: ToolRunDTO | null,
  liveFinished: boolean,
): ToolRunDTO[] {
  if (!live) return runs;
  const stored = liveFinished ? runs.find((run) => run.ID === live.ID) : undefined;
  if (stored) {
    // The stored rows are authoritative once the command ended; the card changes in
    // place instead of disappearing while the transcript reloads. A card the live phase
    // hid stays hidden on the stored row: until the turn ends that row is the latest
    // command, and the position rule alone would draw it for a moment.
    if (live.HideCard && !stored.HideCard) {
      return runs.map((run) => (run.ID === live.ID ? { ...run, HideCard: true } : run));
    }
    return runs;
  }
  return [...runs.filter((run) => run.ID !== live.ID), live];
}
