import assert from 'node:assert/strict';
import test from 'node:test';
import {
  availableClusterTabs,
  defaultAvailableTab,
  hasReadPermission,
  readRememberedTab,
  resolveClusterTab,
  writeRememberedTab,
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

function memoryStorage(): { storage: Storage; store: Map<string, string> } {
  const store = new Map<string, string>();
  const storage = {
    get length() {
      return store.size;
    },
    clear: () => store.clear(),
    getItem: (key: string) => (store.has(key) ? store.get(key)! : null),
    key: (index: number) => [...store.keys()][index] ?? null,
    removeItem: (key: string) => void store.delete(key),
    setItem: (key: string, value: string) => void store.set(key, value),
  } as Storage;
  return { storage, store };
}

function withLocalStorage<T>(storage: Storage, run: () => T): T {
  const previous = Object.getOwnPropertyDescriptor(globalThis, 'localStorage');
  Object.defineProperty(globalThis, 'localStorage', { value: storage, configurable: true });
  try {
    return run();
  } finally {
    if (previous) Object.defineProperty(globalThis, 'localStorage', previous);
    else delete (globalThis as { localStorage?: unknown }).localStorage;
  }
}

test('resolveClusterTab prefers the requested tab, then the remembered one, then the default', () => {
  assert.equal(resolveClusterTab('access', 'console', ['manage', 'console', 'access']), 'access');
  assert.equal(resolveClusterTab(null, 'console', ['manage', 'console', 'access']), 'console');
  assert.equal(resolveClusterTab('access', 'manage', ['console', 'access']), 'access');
  // An unavailable request opens the default, not the remembered tab.
  assert.equal(resolveClusterTab('manage', 'access', ['console', 'access']), 'console');
  assert.equal(resolveClusterTab('manage', 'console', ['console', 'access']), 'console');
  assert.equal(resolveClusterTab(null, 'manage', ['console', 'access']), 'console');
  assert.equal(resolveClusterTab(null, null, ['console', 'access']), 'console');
  assert.equal(resolveClusterTab('manage', 'manage', []), null);
});

test('a remembered tab round-trips per cluster under its own key', () => {
  const { storage, store } = memoryStorage();
  withLocalStorage(storage, () => {
    writeRememberedTab('prod/east', 'console');
    writeRememberedTab('local', 'access');
    assert.equal(store.get('k8s-access.cluster-tab.prod/east'), 'console');
    assert.equal(readRememberedTab('prod/east'), 'console');
    assert.equal(readRememberedTab('local'), 'access');
    assert.equal(readRememberedTab('other'), null);
  });
});

test('an unknown stored tab is treated as no memory', () => {
  const { storage } = memoryStorage();
  withLocalStorage(storage, () => {
    storage.setItem('k8s-access.cluster-tab.prod', 'bogus');
    assert.equal(readRememberedTab('prod'), null);
  });
});

test('blocked storage behaves as no memory and never throws', () => {
  const failing = {
    getItem: () => {
      throw new Error('blocked');
    },
    setItem: () => {
      throw new Error('blocked');
    },
  } as unknown as Storage;
  withLocalStorage(failing, () => {
    assert.equal(readRememberedTab('prod'), null);
    assert.doesNotThrow(() => writeRememberedTab('prod', 'console'));
  });
});
