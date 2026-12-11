import assert from 'node:assert/strict';
import { test } from 'node:test';
import { formatDateTime } from './formatTime.ts';

test('formatDateTime formats an instant in the requested locale', () => {
  // A local Date avoids depending on the machine's time zone: the formatter renders
  // local time, so 10:02 stays 10:02.
  const local = new Date(2026, 11, 4, 10, 2);
  const text = formatDateTime(local.toISOString(), 'en-US');
  assert.match(text, /Dec 4, 2026/);
  assert.match(text, /10:02/);
});

test('formatDateTime hides a missing or invalid value', () => {
  assert.equal(formatDateTime(undefined), '');
  assert.equal(formatDateTime(''), '');
  assert.equal(formatDateTime('not a date'), '');
});
