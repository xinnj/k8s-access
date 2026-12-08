import assert from 'node:assert/strict';
import { test } from 'node:test';
import type { ConsoleEvent } from './sse';
import { addThinkingLine, nextThinking, startThinking } from './thinking.ts';

/** The reducer only reads the fields a test names; the rest of the event is irrelevant. */
function event(fields: Partial<ConsoleEvent>): ConsoleEvent {
  return { type: '', ...fields };
}

test('startThinking opens a panel with no lines', () => {
  assert.deepEqual(startThinking(), { lines: [] });
});

test('addThinkingLine appends the purpose without mutating the old state', () => {
  const open = startThinking();
  const next = addThinkingLine(open, '查找 ingress-nginx Pod');
  assert.deepEqual(next, { lines: ['查找 ingress-nginx Pod'] });
  assert.deepEqual(open, { lines: [] });
});

test('addThinkingLine trims the line and ignores a blank one', () => {
  const open = addThinkingLine(startThinking(), '  first  ');
  assert.deepEqual(open, { lines: ['first'] });
  assert.equal(addThinkingLine(open, '   '), open);
});

test('addThinkingLine leaves a closed panel closed', () => {
  assert.equal(addThinkingLine(null, 'later'), null);
});

test('nextThinking appends the purpose carried by command_started', () => {
  const next = nextThinking(
    startThinking(),
    event({ type: 'command_started', purpose: '查找 ingress-nginx Pod' }),
  );
  assert.deepEqual(next, { lines: ['查找 ingress-nginx Pod'] });
});

test('nextThinking closes the panel when the follow command starts', () => {
  const open = addThinkingLine(startThinking(), 'first');
  assert.equal(nextThinking(open, event({ type: 'command_started', follow: true })), null);
});

test('nextThinking ignores a command without a purpose', () => {
  const open = startThinking();
  assert.equal(nextThinking(open, event({ type: 'command_started' })), open);
});

test('nextThinking closes on run_finished and error', () => {
  const open = startThinking();
  assert.equal(nextThinking(open, event({ type: 'run_finished' })), null);
  assert.equal(nextThinking(open, event({ type: 'error' })), null);
});

test('nextThinking closes when the run waits for a confirmation', () => {
  // The confirmation is interactive; a centered panel must not cover it.
  const open = startThinking();
  assert.equal(nextThinking(open, event({ type: 'confirmation_required' })), null);
});

test('nextThinking keeps the panel open while commands finish', () => {
  const open = startThinking();
  assert.equal(nextThinking(open, event({ type: 'command_finished' })), open);
  assert.equal(nextThinking(open, event({ type: 'output_chunk', data: 'x' })), open);
});
