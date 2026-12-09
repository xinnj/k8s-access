import assert from 'node:assert/strict';
import { test } from 'node:test';
import type { ConsoleEvent } from './sse';
import { LIVE_OUTPUT_MAX, applyLiveEvent, liveRunDTO, mergeLiveRun } from './liveRun.ts';

/** The reducer only reads the fields a test names; the rest of the event is irrelevant. */
function event(fields: Partial<ConsoleEvent>): ConsoleEvent {
  return { type: '', ...fields };
}

test('command_started opens a live run with its badges', () => {
  const run = applyLiveEvent(
    null,
    event({
      type: 'command_started',
      tool_run_id: 'run1',
      command: 'kubectl get pods -w',
      classification: 'read_only',
      initiator: 'user',
      purpose: 'Watch the pods',
    }),
  );
  assert.deepEqual(run, {
    id: 'run1',
    command: 'kubectl get pods -w',
    classification: 'read_only',
    initiator: 'user',
    purpose: 'Watch the pods',
    readOutput: false,
    follow: false,
    output: '',
    finished: false,
  });
});

test('output_chunk appends to the open run', () => {
  let run = applyLiveEvent(null, event({ type: 'command_started', tool_run_id: 'run1' }));
  run = applyLiveEvent(run, event({ type: 'output_chunk', data: 'a\n' }));
  run = applyLiveEvent(run, event({ type: 'output_chunk', data: 'b\n' }));
  assert.equal(run?.output, 'a\nb\n');
});

test('output_chunk without an open run is ignored', () => {
  assert.equal(applyLiveEvent(null, event({ type: 'output_chunk', data: 'x' })), null);
});

test('the live buffer keeps the newest tail', () => {
  let run = applyLiveEvent(null, event({ type: 'command_started', tool_run_id: 'run1' }));
  run = applyLiveEvent(run, event({ type: 'output_chunk', data: 'a'.repeat(LIVE_OUTPUT_MAX) }));
  run = applyLiveEvent(run, event({ type: 'output_chunk', data: 'TAIL' }));
  assert.equal(run?.output.length, LIVE_OUTPUT_MAX);
  assert.ok(run?.output.endsWith('TAIL'));
});

test('a terminal event closes the live run', () => {
  const run = applyLiveEvent(null, event({ type: 'command_started', tool_run_id: 'run1' }));
  for (const type of ['command_denied', 'run_finished', 'error']) {
    assert.equal(applyLiveEvent(run, event({ type })), null, type);
  }
  // command_finished is not one of them: the card stays until the reload replaces it.
  assert.equal(applyLiveEvent(run, event({ type: 'command_finished' }))?.finished, true);
});

test('an intermediate command never draws a live card', () => {
  // read_output=true marks a step whose output goes to the model. Its purpose sentence
  // still shows, but a card appearing and vanishing at every step is the flash the user
  // sees. Hide it from the moment it starts.
  const run = applyLiveEvent(
    null,
    event({
      type: 'command_started',
      tool_run_id: 'run1',
      command: 'kubectl get pods',
      classification: 'read_only',
      initiator: 'assistant',
      read_output: true,
      purpose: 'Find the controller pod',
    }),
  );
  const dto = liveRunDTO(run!);
  assert.equal(dto.HideCard, true);
  assert.equal(dto.Mode, 'analysis');
  assert.equal(dto.Purpose, 'Find the controller pod');
});

test('a final follow keeps its live card', () => {
  const run = applyLiveEvent(
    null,
    event({
      type: 'command_started',
      tool_run_id: 'run1',
      command: 'kubectl logs -f web',
      initiator: 'assistant',
      read_output: false,
      follow: true,
      purpose: 'Follow the logs',
    }),
  );
  assert.notEqual(liveRunDTO(run!).HideCard, true);
});

test('an assistant display command that may be intermediate waits for its row', () => {
  // A non-follow display command may still be followed by another command. Drawing its
  // live card and hiding it on the next step is the flash the live card must avoid; the
  // stored row draws it after the turn proves it was the last command.
  const run = applyLiveEvent(
    null,
    event({
      type: 'command_started',
      tool_run_id: 'run1',
      command: 'kubectl get pods -o wide',
      initiator: 'assistant',
      read_output: false,
      purpose: 'Inspect the pods',
    }),
  );
  assert.equal(liveRunDTO(run!).HideCard, true);
});

test('a typed command keeps its live card even when it reads its output', () => {
  // Only the model marks a step intermediate; a command the user typed is always theirs
  // to see, whatever read_output says.
  const run = applyLiveEvent(
    null,
    event({
      type: 'command_started',
      tool_run_id: 'run1',
      command: 'kubectl get pods',
      initiator: 'user',
      read_output: true,
    }),
  );
  assert.notEqual(liveRunDTO(run!).HideCard, true);
});

test('an intermediate step keeps its sentence after the command finishes', () => {
  // Clearing the live run here would drop the purpose sentence until the transcript
  // reload lands, and the stored row would briefly look like the turn's final command.
  let run = applyLiveEvent(
    null,
    event({
      type: 'command_started',
      tool_run_id: 'run1',
      initiator: 'assistant',
      read_output: true,
      purpose: 'Find the controller pod',
    }),
  );
  run = applyLiveEvent(run, event({ type: 'command_finished', exit_code: 0 }));
  assert.notEqual(run, null);
  assert.equal(run?.finished, true);
  assert.equal(run?.purpose, 'Find the controller pod');
});

test('a finished command keeps its card until the turn ends', () => {
  // Clearing the live run at command_finished removes the card while the transcript
  // reloads; the card then blinks back in. Keep it, marked finished.
  const run = applyLiveEvent(
    null,
    event({
      type: 'command_started',
      tool_run_id: 'run1',
      initiator: 'assistant',
      read_output: false,
    }),
  );
  const finished = applyLiveEvent(run, event({ type: 'command_finished' }));
  assert.notEqual(finished, null);
  assert.equal(finished?.finished, true);
});

test('a running live card replaces its stored row', () => {
  const stored = { ...toolRunDTO('run1'), Output: '' };
  const live = liveRunDTO({
    id: 'run1', command: 'kubectl get pods', classification: 'read_only',
    initiator: 'user', purpose: '', readOutput: false, follow: false, output: 'live output', finished: false,
  });
  const merged = mergeLiveRun([stored], live, false);
  assert.equal(merged.length, 1);
  assert.equal(merged[0].Output, 'live output');
});

test('the stored row replaces a finished live card in place', () => {
  const stored = toolRunDTO('run1');
  const live = liveRunDTO({
    id: 'run1', command: 'kubectl get pods', classification: 'read_only',
    initiator: 'user', purpose: '', readOutput: false, follow: false, output: 'live output', finished: true,
  });
  const merged = mergeLiveRun([stored], live, true);
  assert.equal(merged.length, 1);
  assert.equal(merged[0], stored);
});

test('a finished hidden live card keeps its stored row hidden', () => {
  // Between this step's end and the next step's start, the stored row is the turn's
  // latest command. Without the carried hide decision its card would flash while the
  // transcript reload is in flight.
  const stored = { ...toolRunDTO('run1'), Initiator: 'assistant' as const };
  const live = liveRunDTO({
    id: 'run1', command: 'kubectl get pods -o wide', classification: 'read_only',
    initiator: 'assistant', purpose: 'inspect', readOutput: false, follow: false,
    output: '', finished: true,
  });
  const merged = mergeLiveRun([stored], live, true);
  assert.equal(merged.length, 1);
  assert.equal(merged[0].HideCard, true);
});

test('a finished live card stays until its stored row arrives', () => {
  const live = liveRunDTO({
    id: 'run1', command: 'kubectl get pods', classification: 'read_only',
    initiator: 'user', purpose: '', readOutput: false, follow: false, output: 'live output', finished: true,
  });
  assert.deepEqual(mergeLiveRun([], live, true), [live]);
  assert.deepEqual(mergeLiveRun([], null, false), []);
});

function toolRunDTO(id: string) {
  return {
    ID: id,
    Command: 'kubectl get pods',
    Classification: 'read_only' as const,
    Mode: 'display' as const,
    Initiator: 'user' as const,
    Status: 'finished',
    Sensitive: false,
    Output: 'stored output',
    OutputBytes: 13,
    OutputLines: 1,
  };
}

test('output_reset drops what a failed attempt streamed', () => {
  let run = applyLiveEvent(null, event({ type: 'command_started', tool_run_id: 'run1' }));
  run = applyLiveEvent(run, event({ type: 'output_chunk', data: 'Unauthorized' }));
  run = applyLiveEvent(run, event({ type: 'output_reset' }));
  run = applyLiveEvent(run, event({ type: 'output_chunk', data: 'NAME READY' }));
  assert.equal(run?.output, 'NAME READY');
});

test('a live run renders as a running tool-run card', () => {
  const dto = liveRunDTO({
    id: 'run1',
    command: 'kubectl get pods -w',
    classification: 'mutation',
    initiator: 'assistant',
    purpose: 'Watch the pods',
    readOutput: false,
    follow: true,
    output: 'a\nb',
    finished: false,
  });
  assert.equal(dto.ID, 'run1');
  assert.equal(dto.Status, 'running');
  assert.equal(dto.Classification, 'mutation');
  assert.equal(dto.Initiator, 'assistant');
  assert.equal(dto.Output, 'a\nb');
  assert.equal(dto.OutputBytes, 3);
  assert.equal(dto.OutputLines, 2);
  assert.equal(dto.Purpose, 'Watch the pods');
});
