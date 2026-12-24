import { test } from 'node:test';
import assert from 'node:assert/strict';
import { isTypedCommand } from './rules.ts';
import { parseSSEChunk, parseSuggestionBody } from './sse.ts';

test('parses one complete event', () => {
  const { events, rest } = parseSSEChunk('data: {"type":"text_delta","text":"hi"}\n\n');
  assert.deepEqual(events, ['{"type":"text_delta","text":"hi"}']);
  assert.equal(rest, '');
});

test('keeps a half event in the tail', () => {
  const { events, rest } = parseSSEChunk('data: {"type":"text_del');
  assert.deepEqual(events, []);
  assert.equal(rest, 'data: {"type":"text_del');
});

test('handles two events in one chunk and a trailing partial', () => {
  const { events, rest } = parseSSEChunk('data: {"a":1}\n\ndata: {"b":2}\n\ndata: {"c"');
  assert.deepEqual(events, ['{"a":1}', '{"b":2}']);
  assert.equal(rest, 'data: {"c"');
});

test('ignores the id line the portal sends before each event', () => {
  const { events } = parseSSEChunk('id: 7\ndata: {"type":"text_delta","text":"x"}\n\n');
  assert.deepEqual(events, ['{"type":"text_delta","text":"x"}']);
});

test('isTypedCommand mirrors the server first-token rule', () => {
  assert.equal(isTypedCommand('kubectl get pods'), true);
  assert.equal(isTypedCommand('helm list'), true);
  assert.equal(isTypedCommand('   kubectl   get pods'), true);
  assert.equal(isTypedCommand('why is it crashing?'), false);
  assert.equal(isTypedCommand('kubectlget pods'), false);
  assert.equal(isTypedCommand(''), false);
});

test('parseSuggestionBody reads the new-conversation suggestion', () => {
  assert.equal(parseSuggestionBody('{"suggest_new_conversation":true}'), true);
  assert.equal(parseSuggestionBody('{"suggest_new_conversation":false}'), false);
  assert.equal(parseSuggestionBody('{}'), false);
  assert.equal(parseSuggestionBody('not json'), false);
});
