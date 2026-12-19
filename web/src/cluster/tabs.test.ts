import assert from 'node:assert/strict';
import test from 'node:test';
import {
  availableClusterTabs,
  defaultAvailableTab,
  hasReadPermission,
} from './tabs.ts';

test('ready cluster offers manage, console and access in order', () => {
  assert.deepEqual(
    availableClusterTabs({
      hasAccess: true,
      hasReadAccess: true,
      disabled: false,
      validationState: 'Ready',
      consoleAvailable: true,
      consoleCluster: true,
      manageAvailable: true,
    }),
    ['manage', 'console', 'access'],
  );
});

test('pending cluster offers only access', () => {
  assert.deepEqual(
    availableClusterTabs({
      hasAccess: true,
      hasReadAccess: true,
      disabled: false,
      validationState: 'Pending',
      consoleAvailable: true,
      consoleCluster: false,
      manageAvailable: true,
    }),
    ['access'],
  );
});

test('no access or a disabled cluster offers nothing', () => {
  assert.deepEqual(
    availableClusterTabs({
      hasAccess: false,
      hasReadAccess: true,
      disabled: false,
      validationState: 'Ready',
      consoleAvailable: true,
      consoleCluster: true,
      manageAvailable: true,
    }),
    [],
  );
  assert.deepEqual(
    availableClusterTabs({
      hasAccess: true,
      hasReadAccess: true,
      disabled: true,
      validationState: 'Ready',
      consoleAvailable: true,
      consoleCluster: true,
      manageAvailable: true,
    }),
    [],
  );
});

test('a disabled console or an unavailable manage hides its tab', () => {
  assert.deepEqual(
    availableClusterTabs({
      hasAccess: true,
      hasReadAccess: true,
      disabled: false,
      validationState: 'Ready',
      consoleAvailable: false,
      consoleCluster: true,
      manageAvailable: false,
    }),
    ['access'],
  );
});

test('an unavailable manage falls back to console as the default', () => {
  const tabs = availableClusterTabs({
    hasAccess: true,
    hasReadAccess: true,
    disabled: false,
    validationState: 'Ready',
    consoleAvailable: true,
    consoleCluster: true,
    manageAvailable: false,
  });
  assert.deepEqual(tabs, ['console', 'access']);
  assert.equal(defaultAvailableTab(tabs), 'console');
});

test('a log-search-only grant hides manage and access but keeps console', () => {
  assert.deepEqual(
    availableClusterTabs({
      hasAccess: true,
      hasReadAccess: false,
      disabled: false,
      validationState: 'Ready',
      consoleAvailable: true,
      consoleCluster: true,
      manageAvailable: true,
    }),
    ['console'],
  );
});

test('a log-search-only grant with no console offers nothing', () => {
  assert.deepEqual(
    availableClusterTabs({
      hasAccess: true,
      hasReadAccess: false,
      disabled: false,
      validationState: 'Ready',
      consoleAvailable: false,
      consoleCluster: false,
      manageAvailable: true,
    }),
    [],
  );
});

test('read permission comes from profiles that include the read rules', () => {
  assert.equal(hasReadPermission([]), false);
  assert.equal(hasReadPermission([{ profile: 'log-search' }]), false);
  assert.equal(hasReadPermission([{ profile: 'skills' }]), false);
  for (const profile of ['read', 'write', 'execute', 'cluster-admin']) {
    assert.equal(hasReadPermission([{ profile }]), true, profile);
  }
  assert.equal(
    hasReadPermission([{ profile: 'log-search' }, { profile: 'read' }]),
    true,
  );
});

test('the default is the first available tab', () => {
  assert.equal(defaultAvailableTab(['console', 'access']), 'console');
  assert.equal(defaultAvailableTab([]), null);
});
