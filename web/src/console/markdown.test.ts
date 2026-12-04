import { test } from 'node:test';
import assert from 'node:assert/strict';
import { parseInline, parseMarkdown } from './markdown.ts';

test('parses a fenced code block with its language', () => {
  const blocks = parseMarkdown('Try this:\n```yaml\nlimits:\n  memory: 512Mi\n```\n');
  assert.deepEqual(blocks, [
    { kind: 'para', text: 'Try this:' },
    { kind: 'code', text: 'limits:\n  memory: 512Mi', lang: 'yaml' },
  ]);
});

test('parses a bullet list', () => {
  const blocks = parseMarkdown('- Limit is 256Mi\n- Heap hits 91%\n');
  assert.deepEqual(blocks, [{ kind: 'ul', items: ['Limit is 256Mi', 'Heap hits 91%'] }]);
});

test('parses a numbered list', () => {
  const blocks = parseMarkdown('1. check events\n2. read logs\n');
  assert.deepEqual(blocks, [{ kind: 'ol', items: ['check events', 'read logs'] }]);
});

test('parses a heading', () => {
  const blocks = parseMarkdown('## Cause\n');
  assert.deepEqual(blocks, [{ kind: 'heading', text: 'Cause' }]);
});

test('a hash inside a code block is not a heading', () => {
  const blocks = parseMarkdown('```\n# not a heading\n```\n');
  assert.deepEqual(blocks, [{ kind: 'code', text: '# not a heading', lang: '' }]);
});

test('bold wins over italic', () => {
  const parts = parseInline('**OOMKilled** and *slow*');
  assert.deepEqual(parts, [
    { kind: 'strong', text: 'OOMKilled' },
    { kind: 'text', text: ' and ' },
    { kind: 'em', text: 'slow' },
  ]);
});

test('inline code is not scanned for emphasis', () => {
  const parts = parseInline('use `**literal**` here');
  assert.deepEqual(parts, [
    { kind: 'text', text: 'use ' },
    { kind: 'code', text: '**literal**' },
    { kind: 'text', text: ' here' },
  ]);
});

test('raw HTML is text, never markup', () => {
  const blocks = parseMarkdown('<img src=x onerror=alert(1)>');
  assert.deepEqual(blocks, [{ kind: 'para', text: '<img src=x onerror=alert(1)>' }]);
});

test('a link is left as literal text', () => {
  const parts = parseInline('[docs](https://example.com)');
  assert.deepEqual(parts, [{ kind: 'text', text: '[docs](https://example.com)' }]);
});

test('an unmatched marker is literal text', () => {
  const parts = parseInline('a ** b');
  assert.deepEqual(parts, [{ kind: 'text', text: 'a ** b' }]);
});

test('two paragraphs are separate blocks', () => {
  const blocks = parseMarkdown('first\n\nsecond\n');
  assert.deepEqual(blocks, [
    { kind: 'para', text: 'first' },
    { kind: 'para', text: 'second' },
  ]);
});
