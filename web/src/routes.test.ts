import assert from 'node:assert/strict';
import test from 'node:test';
import { clusterTabHash, parseHash, routeHash } from './routes.ts';

test('cluster route keeps the conversation query', () => {
  assert.deepEqual(parseHash('#/cluster/c1/console?conversation=k1'), {
    name: 'cluster', clusterID: 'c1', tab: 'console', conversation: 'k1',
  });
});

test('an unknown tab is treated as no tab', () => {
  assert.deepEqual(parseHash('#/cluster/c1/nope'), {
    name: 'cluster', clusterID: 'c1', tab: null, conversation: '',
  });
});

test('legacy console keeps cluster and conversation', () => {
  assert.deepEqual(parseHash('#/console?cluster=c1&conversation=k1'), {
    name: 'legacyConsole', clusterID: 'c1', conversation: 'k1',
  });
});

test('bare console is consoleHome', () => {
  assert.deepEqual(parseHash('#/console'), { name: 'consoleHome' });
});

test('root and my kubeconfigs', () => {
  assert.deepEqual(parseHash('#/'), { name: 'home' });
  assert.deepEqual(parseHash(''), { name: 'home' });
  assert.deepEqual(parseHash('#/access'), { name: 'myKubeconfigs' });
});

test('clusterTabHash preserves the conversation', () => {
  assert.equal(clusterTabHash('c1', 'access', 'k1'), '#/cluster/c1/access?conversation=k1');
});

test('routeHash round-trips every route family', () => {
  assert.equal(routeHash({ name: 'home' }), '#/');
  assert.equal(routeHash({ name: 'myKubeconfigs' }), '#/access');
  assert.equal(routeHash({ name: 'consoleHome' }), '#/console');
  assert.equal(
    routeHash({ name: 'cluster', clusterID: 'c1', tab: 'console', conversation: 'k1' }),
    '#/cluster/c1/console?conversation=k1',
  );
  assert.equal(
    routeHash({ name: 'cluster', clusterID: 'c1', tab: null, conversation: '' }),
    '#/cluster/c1',
  );
  assert.equal(
    routeHash({ name: 'legacyConsole', clusterID: 'c1', conversation: 'k1' }),
    '#/console?cluster=c1&conversation=k1',
  );
  assert.equal(routeHash({ name: 'admin', path: '/admin/users' }), '#/admin/users');
  assert.equal(routeHash({ name: 'settings', path: '/settings/retention' }), '#/settings/retention');
});

test('assistant debug routes keep the run id and filter query', () => {
  assert.deepEqual(parseHash('#/admin/assistant-debug'), {
    name: 'assistantDebug',
    runID: '',
    filter: { conversation: '', user: '' },
  });
  assert.deepEqual(
    parseHash('#/admin/assistant-debug?conversation_id=c1&user_id=u1'),
    { name: 'assistantDebug', runID: '', filter: { conversation: 'c1', user: 'u1' } },
  );
  assert.deepEqual(
    parseHash('#/admin/assistant-debug/run/r1?conversation_id=c1&user_id=u1'),
    { name: 'assistantDebug', runID: 'r1', filter: { conversation: 'c1', user: 'u1' } },
  );
});

test('routeHash round-trips the assistant debug run with its filters', () => {
  assert.equal(
    routeHash({ name: 'assistantDebug', runID: '', filter: { conversation: '', user: '' } }),
    '#/admin/assistant-debug',
  );
  assert.equal(
    routeHash({ name: 'assistantDebug', runID: 'r1', filter: { conversation: 'c1', user: 'u1' } }),
    '#/admin/assistant-debug/run/r1?conversation_id=c1&user_id=u1',
  );
});
