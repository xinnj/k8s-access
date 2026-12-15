import assert from 'node:assert/strict';
import test from 'node:test';
import { currentMessages, messagesFor } from './catalog.ts';

test('each language reads its own catalog', () => {
  assert.equal(messagesFor('en').common.save, 'Save');
  assert.equal(messagesFor('zh-CN').common.save, '保存');
});

test('code outside React gets the English fallback without browser storage', () => {
  assert.equal(currentMessages().common.save, 'Save');
});
