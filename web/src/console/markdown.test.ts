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
  assert.deepEqual(blocks, [
    { kind: 'ul', items: [{ text: 'Limit is 256Mi' }, { text: 'Heap hits 91%' }] },
  ]);
});

test('parses a numbered list', () => {
  const blocks = parseMarkdown('1. check events\n2. read logs\n');
  assert.deepEqual(blocks, [
    { kind: 'ol', items: [{ text: 'check events' }, { text: 'read logs' }] },
  ]);
});

test('parses nested bullet lists', () => {
  const blocks = parseMarkdown('- a\n  - b\n    - c\n- d\n');
  assert.deepEqual(blocks, [
    {
      kind: 'ul',
      items: [
        {
          text: 'a',
          children: [
            {
              kind: 'ul',
              items: [
                { text: 'b', children: [{ kind: 'ul', items: [{ text: 'c' }] }] },
              ],
            },
          ],
        },
        { text: 'd' },
      ],
    },
  ]);
});

test('a numbered list may contain a bulleted child list', () => {
  const blocks = parseMarkdown('1. one\n   - sub\n2. two\n');
  assert.deepEqual(blocks, [
    {
      kind: 'ol',
      items: [
        { text: 'one', children: [{ kind: 'ul', items: [{ text: 'sub' }] }] },
        { text: 'two' },
      ],
    },
  ]);
});

test('indented lines continue the item above them', () => {
  const blocks = parseMarkdown('- first item\n  continues here\n  and here\n- second\n');
  assert.deepEqual(blocks, [
    { kind: 'ul', items: [{ text: 'first item continues here and here' }, { text: 'second' }] },
  ]);
});

test('an unindented line ends the list', () => {
  const blocks = parseMarkdown('- a\nAfter the list\n');
  assert.deepEqual(blocks, [
    { kind: 'ul', items: [{ text: 'a' }] },
    { kind: 'para', text: 'After the list' },
  ]);
});

test('an ordered list keeps the number it starts at', () => {
  const blocks = parseMarkdown('14. logging\n15. monitoring\n');
  assert.deepEqual(blocks, [
    { kind: 'ol', start: 14, items: [{ text: 'logging' }, { text: 'monitoring' }] },
  ]);
});

test('a nested ordered list keeps its start number too', () => {
  const blocks = parseMarkdown('- groups\n  5. system\n  6. workloads\n');
  assert.deepEqual(blocks, [
    {
      kind: 'ul',
      items: [
        {
          text: 'groups',
          children: [
            {
              kind: 'ol',
              start: 5,
              items: [{ text: 'system' }, { text: 'workloads' }],
            },
          ],
        },
      ],
    },
  ]);
});

test('changing the marker at one level starts a new list', () => {
  const blocks = parseMarkdown('- a\n1. b\n');
  assert.deepEqual(blocks, [
    { kind: 'ul', items: [{ text: 'a' }] },
    { kind: 'ol', items: [{ text: 'b' }] },
  ]);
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

test('parses a table with a header, alignment and rows', () => {
  const blocks = parseMarkdown(
    '| # | 命名空间 | 说明 |\n|---|:---|---:|\n| 1 | default | 默认 |\n| 2 | my | 业务 |\n',
  );
  assert.deepEqual(blocks, [
    {
      kind: 'table',
      header: ['#', '命名空间', '说明'],
      align: [null, 'left', 'right'],
      rows: [
        ['1', 'default', '默认'],
        ['2', 'my', '业务'],
      ],
    },
  ]);
});

test('a table ends at a blank line', () => {
  const blocks = parseMarkdown('| a | b |\n| --- | --- |\n| 1 | 2 |\n\nAfter.\n');
  assert.deepEqual(blocks, [
    { kind: 'table', header: ['a', 'b'], align: [null, null], rows: [['1', '2']] },
    { kind: 'para', text: 'After.' },
  ]);
});

test('table rows are padded or trimmed to the header width', () => {
  const blocks = parseMarkdown('| a | b |\n| --- | --- |\n| 1 |\n| 2 | 3 | 4 |\n');
  assert.deepEqual(blocks, [
    { kind: 'table', header: ['a', 'b'], align: [null, null], rows: [['1', ''], ['2', '3']] },
  ]);
});

test('a pipe line without a delimiter row stays a paragraph', () => {
  const blocks = parseMarkdown('| not a table |\nplain\n');
  assert.deepEqual(blocks, [{ kind: 'para', text: '| not a table |\nplain' }]);
});

test('two paragraphs are separate blocks', () => {
  const blocks = parseMarkdown('first\n\nsecond\n');
  assert.deepEqual(blocks, [
    { kind: 'para', text: 'first' },
    { kind: 'para', text: 'second' },
  ]);
});
