import assert from 'node:assert/strict';
import { test } from 'node:test';
import type { ConsoleEvent } from './sse.ts';
import { applyAskEvent, type LiveAsk } from './liveAsk.ts';

function event(overrides: Partial<ConsoleEvent>): ConsoleEvent {
  return { type: 'question_required', ...overrides };
}

test('question_required adds a pending ask with its options', () => {
  const asks = applyAskEvent(
    [],
    event({
      tool_call_id: 'ask-1',
      question: 'Which pod should I delete?',
      options: ['web-0', 'web-1'],
    }),
  );
  assert.deepEqual(asks, [
    {
      toolCallID: 'ask-1',
      question: 'Which pod should I delete?',
      options: ['web-0', 'web-1'],
      answer: '',
      status: 'pending',
    },
  ]);
});

test('question_required without options has an empty option list', () => {
  const asks = applyAskEvent([], event({ tool_call_id: 'ask-1', question: 'Which namespace?' }));
  assert.deepEqual(asks[0].options, []);
});

test('question_answered fills the answer by tool call id', () => {
  const pending = applyAskEvent(
    [],
    event({ tool_call_id: 'ask-1', question: 'Which pod?' }),
  );
  const answered = applyAskEvent(
    pending,
    event({ type: 'question_answered', tool_call_id: 'ask-1', answer: 'web-0', status: 'answered' }),
  );
  assert.deepEqual(answered, [
    {
      toolCallID: 'ask-1',
      question: 'Which pod?',
      options: [],
      answer: 'web-0',
      status: 'answered',
    },
  ]);
});

test('an interrupted answer keeps the question without an answer', () => {
  const pending = applyAskEvent([], event({ tool_call_id: 'ask-1', question: 'Which pod?' }));
  const interrupted = applyAskEvent(
    pending,
    event({ type: 'question_answered', tool_call_id: 'ask-1', status: 'interrupted' }),
  );
  assert.deepEqual(interrupted, [
    { toolCallID: 'ask-1', question: 'Which pod?', options: [], answer: '', status: 'interrupted' },
  ]);
});

test('unrelated events keep the same array reference', () => {
  const asks: LiveAsk[] = applyAskEvent([], event({ tool_call_id: 'ask-1', question: 'Which pod?' }));
  assert.strictEqual(applyAskEvent(asks, event({ type: 'text_delta', text: 'hi' })), asks);
  assert.strictEqual(applyAskEvent(asks, event({ type: 'run_finished' })), asks);
  assert.strictEqual(
    applyAskEvent(asks, event({ type: 'question_answered', tool_call_id: 'other', answer: 'x' })),
    asks,
  );
});

test('blank option strings are dropped', () => {
  const asks = applyAskEvent(
    [],
    event({ tool_call_id: 'ask-1', question: 'Which pod?', options: ['web-0', '  ', 'web-1'] }),
  );
  assert.deepEqual(asks[0].options, ['web-0', 'web-1']);
});
