import assert from 'node:assert/strict';
import { test } from 'node:test';
import { FOLLOW_SLACK, isAtBottom } from './followScroll.ts';

test('the bottom is reached exactly at the end', () => {
  assert.equal(isAtBottom(676, 1000, 324), true);
});

test('a small distance within the slack still counts as the bottom', () => {
  assert.equal(isAtBottom(1000 - 324 - FOLLOW_SLACK, 1000, 324), true);
});

test('one pixel past the slack means the reader scrolled away', () => {
  assert.equal(isAtBottom(1000 - 324 - FOLLOW_SLACK - 1, 1000, 324), false);
});
