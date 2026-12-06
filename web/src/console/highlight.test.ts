import { test } from 'node:test';
import assert from 'node:assert/strict';
import { countOccurrences, splitMatches } from './highlight.ts';

test('counts every non-overlapping occurrence', () => {
  assert.equal(countOccurrences('OOMKilled then OOMKilled again', 'oomkilled'), 2);
  assert.equal(countOccurrences('aaaa', 'aa'), 2);
  assert.equal(countOccurrences('nothing here', 'zzz'), 0);
  assert.equal(countOccurrences('anything', ''), 0);
});

test('splitMatches numbers occurrences from the given offset', () => {
  const parts = splitMatches('a hit and a hit', 'hit', 3);
  assert.deepEqual(parts, [
    { text: 'a ', hit: false, occurrence: -1 },
    { text: 'hit', hit: true, occurrence: 3 },
    { text: ' and a ', hit: false, occurrence: -1 },
    { text: 'hit', hit: true, occurrence: 4 },
  ]);
});

test('splitMatches returns the text unchanged when there is no match', () => {
  assert.deepEqual(splitMatches('plain text', 'zzz', 0), [
    { text: 'plain text', hit: false, occurrence: -1 },
  ]);
});
