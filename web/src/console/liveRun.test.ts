import assert from 'node:assert/strict';
import { test } from 'node:test';
import type { ConsoleEvent } from './sse';
import { LIVE_OUTPUT_MAX, applyLiveEvent, liveRunDTO } from './liveRun.ts';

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
    output: '',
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
  for (const type of ['command_finished', 'command_denied', 'run_finished', 'error']) {
    assert.equal(applyLiveEvent(run, event({ type })), null, type);
  }
});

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
    output: 'a\nb',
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
