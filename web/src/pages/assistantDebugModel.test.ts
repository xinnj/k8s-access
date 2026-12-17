import assert from 'node:assert/strict';
import test from 'node:test';
import { messagesFor } from '../i18n/catalog.ts';
import {
  formatDuration,
  groupRole,
  initialsOf,
  prettyJSON,
  stepKind,
  toolInputText,
} from './assistantDebugModel.ts';

test('initials use the first and last name, or the first two characters of an email', () => {
  assert.equal(initialsOf('Maya Chen', 'maya@example.com'), 'MC');
  assert.equal(initialsOf('', 'dev@example.com'), 'DE');
  assert.equal(initialsOf('  ', ''), '?');
});

test('duration renders seconds with one decimal and small values in ms', () => {
  assert.equal(formatDuration(2900), '2.9 s');
  assert.equal(formatDuration(950), '950 ms');
  assert.equal(formatDuration(0), '0 s');
});

test('a tool-result-only user message is shown as a tool result', () => {
  assert.deepEqual(
    groupRole({
      role: 'user',
      content: [{ type: 'tool_result', tool_call_id: 'c1', text: 'ok' }],
    }),
    { role: 'tool', sentAsUserMessage: true },
  );
  assert.deepEqual(
    groupRole({ role: 'assistant', content: [{ type: 'text', text: 'hi' }] }),
    { role: 'assistant', sentAsUserMessage: false },
  );
  assert.deepEqual(
    groupRole({ role: 'user', content: [{ type: 'text', text: 'question' }] }),
    { role: 'user', sentAsUserMessage: false },
  );
});

test('step kind names a failure, a tool call, or a final answer', () => {
  const t = messagesFor('en');
  assert.equal(stepKind({ error: 'boom' }, null, t), 'Failed request');
  assert.equal(
    stepKind({}, { content: [{ type: 'tool_call', tool_name: 'run_command' }] }, t),
    'Tool call',
  );
  assert.equal(stepKind({}, { content: [{ type: 'text', text: 'done' }] }, t), 'Final answer');
  assert.equal(stepKind({ result: 'tool_call' }, null, t), 'Tool call');
  assert.equal(stepKind({ result: 'answer' }, null, t), 'Final answer');
});

test('tool input stays raw text when it is a string and is pretty-printed otherwise', () => {
  assert.equal(toolInputText('{"a":1}'), '{"a":1}');
  assert.equal(toolInputText({ a: 1 }), '{\n  "a": 1\n}');
  assert.equal(prettyJSON('plain'), 'plain');
});
