import assert from 'node:assert/strict';
import { test } from 'node:test';
import { messageText } from './transcriptModel.ts';

test('messageText prefers display_text over the full prompt', () => {
  const content = [
    {
      type: 'text',
      text: 'I ran this command in the cluster console.\n\nMy question: why?',
      display_text: 'why?',
    },
  ];
  assert.equal(messageText(content), 'why?');
});

test('messageText falls back to lowercase and uppercase text', () => {
  assert.equal(messageText([{ type: 'text', text: 'hello' }]), 'hello');
  assert.equal(messageText([{ type: 'text', Text: 'hello' }]), 'hello');
});
