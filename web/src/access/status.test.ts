import assert from 'node:assert/strict';
import test from 'node:test';
import { statusChips } from './status.ts';

test('a ready direct cluster shows connected, direct and tls', () => {
  assert.deepEqual(statusChips({ validationState: 'Ready', accessMode: 'direct', disabled: false }), [
    'connected',
    'direct',
    'tls',
  ]);
});

test('a disabled cluster replaces connected with disabled', () => {
  assert.deepEqual(statusChips({ validationState: 'Ready', accessMode: 'tunnel', disabled: true }), [
    'disabled',
    'tunnel',
    'tls',
  ]);
});

test('pending and degraded keep their own chip', () => {
  assert.deepEqual(statusChips({ validationState: 'Pending', accessMode: 'direct', disabled: false }), [
    'pending',
    'direct',
    'tls',
  ]);
  assert.deepEqual(
    statusChips({ validationState: 'Degraded', accessMode: 'direct', disabled: false }),
    ['degraded', 'direct', 'tls'],
  );
});
