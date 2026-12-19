import assert from 'node:assert/strict';
import { test } from 'node:test';
import { filterSkills, slashQuery, stepHighlight } from './skillMenu.ts';

const skills = [
  { name: 'checkout', description: 'Troubleshoot checkout.' },
  { name: 'database', description: 'Postgres checks.' },
];

test('slashQuery recognizes a leading slash without whitespace', () => {
  assert.equal(slashQuery('/'), '');
  assert.equal(slashQuery('/pay'), 'pay');
  assert.equal(slashQuery('/pay x'), null);
  assert.equal(slashQuery('hello'), null);
  assert.equal(slashQuery(' /x'), null);
  assert.equal(slashQuery(''), null);
});

test('filterSkills matches name and description case-insensitively', () => {
  assert.deepEqual(filterSkills(skills, ''), skills);
  assert.deepEqual(filterSkills(skills, 'CHECKOUT'), [skills[0]]);
  assert.deepEqual(filterSkills(skills, 'POSTGRES'), [skills[1]]);
  assert.deepEqual(filterSkills(skills, 'nope'), []);
});

test('stepHighlight wraps in both directions', () => {
  assert.equal(stepHighlight(0, -1, 3), 2);
  assert.equal(stepHighlight(2, 1, 3), 0);
  assert.equal(stepHighlight(0, 1, 0), 0);
  assert.equal(stepHighlight(1, -1, 0), 0);
});
