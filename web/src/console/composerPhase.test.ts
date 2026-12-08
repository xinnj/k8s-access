import assert from 'node:assert/strict';
import { test } from 'node:test';
import { commandPhase } from './composerPhase.ts';

test('a typed command names the command phase', () => {
  assert.equal(commandPhase(true, 'command', false), true);
});

test('a model turn that started a command names the command phase too', () => {
  // "持续显示 ... 日志" starts a chat turn, but the live card shows a command running;
  // the composer must say so instead of waiting for the assistant.
  assert.equal(commandPhase(true, 'chat', true), true);
});

test('a model turn without a running command stays in the chat phase', () => {
  assert.equal(commandPhase(true, 'chat', false), false);
});

test('nothing in flight is not any command phase', () => {
  assert.equal(commandPhase(false, null, true), false);
});
