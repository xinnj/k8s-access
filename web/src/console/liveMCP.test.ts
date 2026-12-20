import assert from 'node:assert/strict';
import { test } from 'node:test';
import type { ConsoleEvent } from './sse.ts';
import {
  applyMCPEvent,
  applyWaitEvent,
  type LiveMCPCall,
} from './liveMCP.ts';

/** The reducer only reads the fields a test names; the rest of the event is irrelevant. */
function event(fields: Partial<ConsoleEvent>): ConsoleEvent {
  return { type: '', ...fields };
}

function confirmed(overrides: Partial<ConsoleEvent> = {}): ConsoleEvent {
  return event({
    type: 'mcp_confirmation_required',
    conversation_id: 'conv1',
    tool_call_id: 'call1',
    mcp_call_id: 'mcp1',
    server: 'monitoring',
    tool: 'get_alerts',
    arguments: '{"service":"api"}',
    ...overrides,
  });
}

function started(overrides: Partial<ConsoleEvent> = {}): ConsoleEvent {
  return event({
    type: 'mcp_call_started',
    tool_call_id: 'call1',
    mcp_call_id: 'mcp1',
    server: 'monitoring',
    tool: 'get_alerts',
    arguments: '{"service":"api"}',
    ...overrides,
  });
}

function finished(overrides: Partial<ConsoleEvent> = {}): ConsoleEvent {
  return event({
    type: 'mcp_call_finished',
    tool_call_id: 'call1',
    mcp_call_id: 'mcp1',
    server: 'monitoring',
    tool: 'get_alerts',
    status: 'finished',
    is_error: false,
    output: '{"alerts":[]}',
    reason: '',
    ...overrides,
  });
}

function waitFinished(overrides: Partial<ConsoleEvent> = {}): ConsoleEvent {
  return event({
    type: 'wait_finished',
    tool_call_id: 'wait1',
    seconds: 10,
    status: 'finished',
    ...overrides,
  });
}

function liveCall(overrides: Partial<LiveMCPCall> = {}): LiveMCPCall {
  return {
    id: 'mcp1',
    toolCallID: 'call1',
    server: 'monitoring',
    tool: 'get_alerts',
    arguments: '{"service":"api"}',
    status: 'awaiting_confirmation',
    isError: false,
    output: '',
    reason: '',
    ...overrides,
  };
}

test('confirmation, started and finished fold into one live MCP call', () => {
  let calls = applyMCPEvent([], confirmed());
  assert.deepEqual(calls, [liveCall()]);
  calls = applyMCPEvent(calls, started());
  assert.deepEqual(calls, [liveCall({ status: 'running' })]);
  calls = applyMCPEvent(calls, finished());
  assert.deepEqual(calls, [liveCall({ status: 'finished', output: '{"alerts":[]}' })]);
});

test('a failed finished event records the error flag and reason', () => {
  const calls = applyMCPEvent(
    [],
    finished({ status: 'failed', is_error: true, output: '', reason: 'connection refused' }),
  );
  assert.deepEqual(calls, [
    liveCall({
      status: 'failed',
      isError: true,
      output: '',
      reason: 'connection refused',
      arguments: '',
    }),
  ]);
});

test('finished without a prior started creates the call', () => {
  const calls = applyMCPEvent([], finished());
  assert.deepEqual(calls, [
    liveCall({ status: 'finished', output: '{"alerts":[]}', arguments: '' }),
  ]);
});

test('confirmation and started upsert the same call instead of duplicating', () => {
  const first = applyMCPEvent([], confirmed());
  const reconfirmed = applyMCPEvent(first, confirmed({ arguments: '{"service":"web"}' }));
  assert.equal(reconfirmed.length, 1);
  assert.equal(reconfirmed[0].arguments, '{"service":"web"}');
  const running = applyMCPEvent(reconfirmed, started());
  assert.equal(running.length, 1);
  assert.equal(running[0].status, 'running');
});

test('denied and interrupted finished events keep their status', () => {
  const denied = applyMCPEvent(
    [liveCall({ status: 'running' })],
    finished({ status: 'denied', reason: 'denied', output: '' }),
  );
  assert.equal(denied[0].status, 'denied');
  assert.equal(denied[0].reason, 'denied');
  const interrupted = applyMCPEvent(
    [liveCall({ status: 'running' })],
    finished({ status: 'interrupted', reason: 'stopped', output: '' }),
  );
  assert.equal(interrupted[0].status, 'interrupted');
  assert.equal(interrupted[0].reason, 'stopped');
});

test('unrelated events keep the same array reference', () => {
  const calls = [liveCall()];
  assert.strictEqual(applyMCPEvent(calls, event({ type: 'text_delta', text: 'hi' })), calls);
  assert.strictEqual(applyMCPEvent(calls, event({ type: 'run_finished' })), calls);
  assert.strictEqual(
    applyMCPEvent(calls, waitFinished()),
    calls,
  );
});

test('wait_finished appends and upserts by tool call id', () => {
  const first = applyWaitEvent([], waitFinished());
  assert.deepEqual(first, [{ toolCallID: 'wait1', seconds: 10, status: 'finished' }]);
  const updated = applyWaitEvent(first, waitFinished({ seconds: 3, status: 'interrupted' }));
  assert.deepEqual(updated, [{ toolCallID: 'wait1', seconds: 3, status: 'interrupted' }]);
  const second = applyWaitEvent(updated, waitFinished({ tool_call_id: 'wait2', seconds: 4 }));
  assert.deepEqual(second, [
    { toolCallID: 'wait1', seconds: 3, status: 'interrupted' },
    { toolCallID: 'wait2', seconds: 4, status: 'finished' },
  ]);
});

test('a wait event without seconds counts as zero and other events keep the reference', () => {
  const waits = applyWaitEvent(
    [],
    waitFinished({ seconds: undefined, status: undefined }),
  );
  assert.deepEqual(waits, [{ toolCallID: 'wait1', seconds: 0, status: 'finished' }]);
  assert.strictEqual(applyWaitEvent(waits, event({ type: 'mcp_call_started' })), waits);
  assert.strictEqual(applyWaitEvent(waits, event({ type: 'run_finished' })), waits);
});
