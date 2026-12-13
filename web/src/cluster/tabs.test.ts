import assert from 'node:assert/strict';
import test from 'node:test';
import { availableClusterTabs, defaultAvailableTab } from './tabs.ts';

test('ready cluster offers manage, console and access in order', () => {
  assert.deepEqual(
    availableClusterTabs({
      hasAccess: true,
      disabled: false,
      validationState: 'Ready',
      consoleAvailable: true,
      consoleCluster: true,
      manageEnabled: true,
    }),
    ['manage', 'console', 'access'],
  );
});

test('pending cluster offers only access', () => {
  assert.deepEqual(
    availableClusterTabs({
      hasAccess: true,
      disabled: false,
      validationState: 'Pending',
      consoleAvailable: true,
      consoleCluster: false,
      manageEnabled: true,
    }),
    ['access'],
  );
});

test('no access or a disabled cluster offers nothing', () => {
  assert.deepEqual(
    availableClusterTabs({
      hasAccess: false,
      disabled: false,
      validationState: 'Ready',
      consoleAvailable: true,
      consoleCluster: true,
      manageEnabled: true,
    }),
    [],
  );
  assert.deepEqual(
    availableClusterTabs({
      hasAccess: true,
      disabled: true,
      validationState: 'Ready',
      consoleAvailable: true,
      consoleCluster: true,
      manageEnabled: true,
    }),
    [],
  );
});

test('a disabled console or manage feature hides its tab', () => {
  assert.deepEqual(
    availableClusterTabs({
      hasAccess: true,
      disabled: false,
      validationState: 'Ready',
      consoleAvailable: false,
      consoleCluster: true,
      manageEnabled: false,
    }),
    ['access'],
  );
});

test('the default is the first available tab', () => {
  assert.equal(defaultAvailableTab(['console', 'access']), 'console');
  assert.equal(defaultAvailableTab([]), null);
});
