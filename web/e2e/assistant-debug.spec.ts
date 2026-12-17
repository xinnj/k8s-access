import { expect, test, type Page } from '@playwright/test';

const admin = {
  user: {
    id: 'u-admin',
    email: 'admin@example.com',
    display_name: 'Dana Admin',
    enabled: true,
    is_admin: true,
    must_change_password: false,
    sso_linked: false,
  },
  groups: ['platform-admins'],
  auth_method: 'local',
};

const member = {
  user: {
    id: 'u-member',
    email: 'member@example.com',
    display_name: 'Mo Member',
    enabled: true,
    is_admin: false,
    must_change_password: false,
    sso_linked: false,
  },
  groups: ['platform'],
  auth_method: 'local',
};

const users = {
  users: [
    { id: 'u-admin', email: 'admin@example.com', display_name: 'Dana Admin', enabled: true, is_admin: true, must_change_password: false, sso_linked: false },
    { id: 'u-maya', email: 'maya@example.com', display_name: 'Maya Chen', enabled: true, is_admin: false, must_change_password: false, sso_linked: false },
    { id: 'u-dev', email: 'dev@example.com', display_name: 'Dev Patel', enabled: true, is_admin: false, must_change_password: false, sso_linked: false },
  ],
  total: 3,
};

const conversation = {
  id: 'conv-1',
  cluster_id: 'c1',
  cluster_name: 'prod',
  title: 'Why is api-7f9 restarting?',
  created_at: '2026-12-18T10:00:00Z',
  last_activity_at: '2026-12-18T10:00:02Z',
};

const capturedConversation = {
  id: 'conv-1',
  title: 'Why is api-7f9 restarting?',
  user_id: 'u-maya',
  user_display_name: 'Maya Chen',
  user_email: 'maya@example.com',
  cluster_id: 'c1',
  cluster: 'prod',
  run_count: 1,
  call_count: 2,
  last_captured_at: '2026-12-18T10:00:02Z',
};

const runOne = {
  id: 'run-1',
  conversation_id: 'conv-1',
  conversation_title: 'Why is api-7f9 restarting?',
  user_id: 'u-maya',
  user_display_name: 'Maya Chen',
  user_email: 'maya@example.com',
  cluster_id: 'c1',
  cluster: 'prod',
  kind: 'chat',
  provider: 'anthropic',
  model: 'claude-sonnet-4-5',
  created_at: '2026-12-18T10:00:00Z',
  call_count: 2,
  error_count: 0,
  duration_ms: 6200,
};

const runTwo = {
  id: 'run-2',
  conversation_id: 'conv-2',
  conversation_title: 'Rollout failed',
  user_id: 'u-dev',
  user_display_name: 'Dev Patel',
  user_email: 'dev@example.com',
  cluster_id: 'c1',
  cluster: 'devops',
  kind: 'chat',
  provider: 'anthropic',
  model: 'claude-sonnet-4-5',
  created_at: '2026-12-18T09:00:00Z',
  call_count: 1,
  error_count: 1,
  duration_ms: 1200,
};

const callOne = {
  id: 'call-1',
  step: 1,
  error: '',
  result: 'tool_call',
  duration_ms: 2900,
  created_at: '2026-12-18T10:00:01Z',
};

const callTwo = {
  id: 'call-2',
  step: 2,
  error: '',
  result: 'answer',
  duration_ms: 3300,
  created_at: '2026-12-18T10:00:05Z',
};

const toolCall = {
  type: 'tool_call',
  tool_call_id: 'toolu_01Q7mL9xK2',
  tool_name: 'run_command',
  input: { command: ['kubectl', 'describe', 'pod', 'api-7f9'], read_output: true },
};

const systemPrompt = 'You are the Kubernetes assistant inside k8s-access.';

const requestOne = {
  version: 1,
  system: systemPrompt,
  messages: [{ role: 'user', content: [{ type: 'text', text: 'Why is api-7f9 restarting?' }] }],
  tools: [
    {
      name: 'run_command',
      description: 'Run one kubectl or helm command against the current cluster.',
      input_schema: { type: 'object', properties: { command: { type: 'array' } } },
    },
  ],
  max_tokens: 4096,
};

const responseOne = {
  version: 1,
  content: [toolCall],
  stop_reason: 'tool_use',
};

const toolResult = {
  type: 'tool_result',
  tool_call_id: 'toolu_01Q7mL9xK2',
  tool_name: 'run_command',
  text: 'exit code 0\nName: api-7f9\nReason: OOMKilled',
  is_error: false,
};

const requestTwo = {
  version: 1,
  system: systemPrompt,
  messages: [
    { role: 'user', content: [{ type: 'text', text: 'Why is api-7f9 restarting?' }] },
    { role: 'assistant', content: [toolCall] },
    { role: 'user', content: [toolResult] },
  ],
  tools: requestOne.tools,
  max_tokens: 4096,
};

const responseTwo = {
  version: 1,
  content: [{ type: 'text', text: 'The pod is OOMKilled. Raise the memory limit.' }],
  stop_reason: 'end_turn',
};

type State = {
  enabled: boolean;
  started_at: string | null;
  runs: number;
  calls: number;
};

/**
 * Serves the admin debug page. The state handlers mutate `state`, so toggling capture
 * and clearing calls actually change subsequent GET responses. Requests are recorded
 * for assertions on method, URL, query, and body.
 */
async function asAdmin(page: Page, initial: Partial<State> = {}) {
  const state = {
    enabled: true,
    started_at: '2026-12-18T10:02:00Z',
    runs: 2,
    calls: 3,
    ...initial,
  } as State;
  const requests: {
    method: string;
    url: string;
    body: unknown;
  }[] = [];
  const currentRuns = [runOne, runTwo];
  let cleared = false;
  let conversationQuery: unknown = null;

  await page.route('**/k8s-access/api/v1/me', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(admin) }),
  );
  await page.route('**/k8s-access/api/v1/me/access', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ clusters: [], orphaned_clusters: [] }),
    }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/status', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ enabled: true, configured: true, console_available: true, ai_enabled: true }),
    }),
  );
  await page.route('**/k8s-access/api/v1/admin/users', (route) => {
    requests.push({ method: route.request().method(), url: route.request().url(), body: null });
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(users),
    });
  });
  await page.route(/\/api\/v1\/admin\/assistant\/debug(\?.*)?$/, async (route) => {
    const request = route.request();
    const method = request.method();
    const body = method === 'PUT' ? JSON.parse(request.postData() || '{}') : null;
    requests.push({ method, url: request.url(), body });
    if (method === 'PUT') {
      const enabled = Boolean((body as { enabled?: boolean }).enabled);
      state.enabled = enabled;
      state.started_at = enabled ? '2026-12-18T10:02:00Z' : null;
    }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        enabled: state.enabled,
        started_at: state.started_at,
        runs: state.runs,
        calls: state.calls,
      }),
    });
  });
  await page.route(/\/api\/v1\/admin\/assistant\/debug\/conversations(\?.*)?$/, (route) => {
    const url = new URL(route.request().url());
    conversationQuery = {
      query: url.searchParams.get('query'),
      limit: url.searchParams.get('limit'),
    };
    requests.push({ method: 'GET', url: route.request().url(), body: null });
    const query = (url.searchParams.get('query') || '').toLowerCase();
    const list = [capturedConversation].filter(
      (item) =>
        !query ||
        item.title.toLowerCase().includes(query) ||
        item.user_email.toLowerCase().includes(query) ||
        item.user_display_name.toLowerCase().includes(query),
    );
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ conversations: cleared ? [] : list }),
    });
  });
  await page.route(/\/api\/v1\/admin\/assistant\/debug\/runs(\?.*)?$/, (route) => {
    const url = new URL(route.request().url());
    requests.push({ method: 'GET', url: route.request().url(), body: null });
    if (cleared || state.runs === 0) {
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ runs: [], total: 0 }),
      });
    }
    const conversationId = url.searchParams.get('conversation_id');
    const userId = url.searchParams.get('user_id');
    const filtered = currentRuns.filter(
      (run) =>
        (!conversationId || run.conversation_id === conversationId) &&
        (!userId || run.user_id === userId),
    );
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ runs: filtered, total: filtered.length }),
    });
  });
  await page.route(/\/api\/v1\/admin\/assistant\/debug\/runs\/run-1$/, (route) => {
    requests.push({ method: 'GET', url: route.request().url(), body: null });
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ run: runOne, calls: [callOne, callTwo] }),
    });
  });
  await page.route(/\/api\/v1\/admin\/assistant\/debug\/calls\/call-1$/, (route) => {
    requests.push({ method: 'GET', url: route.request().url(), body: null });
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        call: { ...callOne, request: requestOne, response: responseOne },
      }),
    });
  });
  await page.route(/\/api\/v1\/admin\/assistant\/debug\/calls\/call-2$/, (route) => {
    requests.push({ method: 'GET', url: route.request().url(), body: null });
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        call: { ...callTwo, request: requestTwo, response: responseTwo },
      }),
    });
  });
  await page.route(/\/api\/v1\/admin\/assistant\/debug\/calls$/, (route) => {
    const request = route.request();
    requests.push({ method: request.method(), url: request.url(), body: null });
    if (request.method() === 'DELETE') {
      cleared = true;
      state.runs = 0;
      state.calls = 0;
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ runs: 2, calls: 3 }),
      });
    }
    return route.fulfill({ status: 405, body: '' });
  });

  return {
    state,
    requests,
    get conversationQuery() {
      return conversationQuery;
    },
  };
}

async function asMember(page: Page) {
  await page.route('**/k8s-access/api/v1/me', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(member) }),
  );
  await page.route('**/k8s-access/api/v1/me/access', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ clusters: [], orphaned_clusters: [] }),
    }),
  );
}

test('an admin sees Assistant debug in Administration and the page loads', async ({ page }) => {
  const state = await asAdmin(page);
  await page.goto('/#/admin/assistant-debug');

  await expect(page.getByRole('heading', { name: 'Assistant debug' })).toBeVisible();
  await expect(page.locator('.debug-status-pill')).toHaveText('Capture is on');
  await expect(page.getByText('2 runs · 3 calls')).toBeVisible();
  await expect(page.getByRole('cell', { name: /Why is api-7f9 restarting\?/ })).toBeVisible();
  await expect(page.getByRole('cell', { name: /Rollout failed/ })).toBeVisible();
  expect(state.requests.some((r) => r.method === 'GET' && r.url.includes('/runs'))).toBe(true);
});

test('a non-admin sees no menu item and is sent away from the page', async ({ page }) => {
  await asMember(page);
  await page.goto('/#/admin/assistant-debug');
  await expect(page).toHaveURL(/#\/access/);
  await expect(page.getByRole('menuitem', { name: /assistant debug/i })).toHaveCount(0);
  await expect(page.getByRole('heading', { name: 'Assistant debug' })).toHaveCount(0);
});

test('capture can be stopped and started, sending the right PUT bodies', async ({ page }) => {
  const state = await asAdmin(page);
  await page.goto('/#/admin/assistant-debug');
  await expect(page.locator('.debug-status-pill')).toHaveText('Capture is on');

  await page.getByRole('button', { name: 'Stop capture' }).click();
  await expect(page.locator('.debug-status-pill')).toHaveText('Capture is off');
  const stopPut = state.requests.find((r) => r.method === 'PUT');
  expect(stopPut?.body).toEqual({ enabled: false });
  expect(stopPut?.url).toContain('/api/v1/admin/assistant/debug');

  await page.getByRole('button', { name: 'Turn capture on' }).click();
  await expect(page.locator('.debug-status-pill')).toHaveText('Capture is on');
  const puts = state.requests.filter((r) => r.method === 'PUT');
  expect(puts[puts.length - 1].body).toEqual({ enabled: true });
});

test('a conversation filter is sent as conversation_id and narrows the runs', async ({ page }) => {
  const state = await asAdmin(page);
  await page.goto('/#/admin/assistant-debug');
  await expect(page.getByRole('cell', { name: /Rollout failed/ })).toBeVisible();

  await page.locator('.debug-filter-conversation .debug-pick-trigger').click();
  await expect(page.getByText('Maya Chen · prod · 1 run · 2 calls')).toBeVisible();
  await page.getByRole('option', { name: /Why is api-7f9 restarting\?/ }).click();

  await expect.poll(() => new URL(page.url()).hash).toContain('conversation_id=conv-1');
  await expect(page.getByRole('cell', { name: /Rollout failed/ })).toHaveCount(0);
  await expect(page.getByRole('cell', { name: /Why is api-7f9 restarting\?/ })).toBeVisible();
  await expect(page.getByText('1 run', { exact: true })).toBeVisible();
  const filtered = state.requests.filter(
    (r) => r.method === 'GET' && r.url.includes('/runs?') && r.url.includes('conversation_id=conv-1'),
  );
  expect(filtered.length).toBeGreaterThan(0);
});

test('a user filter combines with the conversation filter, and Clear filters resets both', async ({ page }) => {
  const state = await asAdmin(page);
  await page.goto('/#/admin/assistant-debug');

  await page.locator('.debug-filter-user .debug-pick-trigger').click();
  await page.getByRole('option', { name: /Maya Chen/ }).click();
  await expect.poll(() => new URL(page.url()).hash).toContain('user_id=u-maya');
  await expect(page.getByText('1 run', { exact: true })).toBeVisible();

  // The conversation filter combines: filtering by a different user's conversation
  // yields no rows and the empty filtered message.
  await page.locator('.debug-filter-conversation .debug-pick-trigger').click();
  await page.getByRole('option', { name: /Why is api-7f9 restarting\?/ }).click();
  await expect.poll(() => new URL(page.url()).hash).toContain('conversation_id=conv-1');
  expect(state.requests.some((r) => r.url.includes('user_id=u-maya') && r.url.includes('conversation_id=conv-1'))).toBe(true);

  await page.getByRole('button', { name: 'Clear filters' }).click();
  await expect.poll(() => new URL(page.url()).hash).toBe('#/admin/assistant-debug');
  await expect(page.getByRole('cell', { name: /Rollout failed/ })).toBeVisible();
  await expect(page.getByText('2 runs', { exact: true })).toBeVisible();
});

test('no matching filters show the filtered empty state', async ({ page }) => {
  await asAdmin(page);
  await page.goto('/#/admin/assistant-debug?conversation_id=conv-1&user_id=u-dev');
  await expect(page.getByText('No captured runs match these filters.')).toBeVisible();
});

test('opening a run loads its calls only on selection and renders request/response literally', async ({ page }) => {
  const state = await asAdmin(page);
  await page.goto('/#/admin/assistant-debug?conversation_id=conv-1');

  await page.getByRole('cell', { name: /Why is api-7f9 restarting\?/ }).click();
  await expect.poll(() => new URL(page.url()).hash).toBe(
    '#/admin/assistant-debug/run/run-1?conversation_id=conv-1',
  );
  // The run page comes up with its calls; the first call's payload is fetched.
  await expect(page.locator('.debug-call-nav-no', { hasText: 'Call 1' })).toBeVisible();
  await expect(page.locator('.debug-call-nav-no', { hasText: 'Call 2' })).toBeVisible();
  await expect(page.locator('.debug-call-nav-label').filter({ hasText: 'Tool call' })).toBeVisible();
  await expect(page.locator('.debug-call-nav-label').filter({ hasText: 'Final answer' })).toBeVisible();
  await expect(page.getByText('run_command').first()).toBeVisible();
  await expect(page.locator('.debug-block pre').first()).toContainText('"describe"');

  // Only the selected call's payload was fetched, not both.
  const callGets = state.requests.filter((r) => r.url.includes('/calls/call-'));
  expect(callGets.map((r) => r.url.split('/calls/')[1])).toEqual(['call-1']);

  // Expand the system prompt and check its text.
  await page.locator('details.debug-fold summary', { hasText: 'System prompt' }).click();
  await expect(page.locator('details.debug-fold[open] pre').filter({ hasText: systemPrompt }).first()).toBeVisible();

  // Switch to Call 2: fetches its payload and shows the tool result sent back.
  await page.getByRole('button', { name: /Call 2/ }).click();
  await expect(page.locator('.debug-text').filter({ hasText: 'The pod is OOMKilled. Raise the memory limit.' })).toBeVisible();
  await expect(page.locator('.debug-block-type', { hasText: 'tool_result' })).toBeVisible();
  await expect(page.locator('.debug-run-meta').getByText('Maya Chen')).toBeVisible();
  const callGetsAfter = state.requests.filter((r) => r.url.includes('/calls/call-'));
  expect(callGetsAfter.map((r) => r.url.split('/calls/')[1])).toEqual(['call-1', 'call-2']);
});

test('the Back button returns to the filtered list', async ({ page }) => {
  await asAdmin(page);
  await page.goto('#/admin/assistant-debug/run/run-1?conversation_id=conv-1&user_id=u-maya');
  await expect(page.getByRole('button', { name: /Back to captured runs/ })).toBeVisible();
  await page.getByRole('button', { name: /Back to captured runs/ }).click();
  await expect.poll(() => new URL(page.url()).hash).toBe(
    '#/admin/assistant-debug?conversation_id=conv-1&user_id=u-maya',
  );
});

test('clearing captured messages asks for confirmation and shows the result', async ({ page }) => {
  const state = await asAdmin(page);
  await page.goto('/#/admin/assistant-debug');
  await expect(page.getByRole('cell', { name: /Rollout failed/ })).toBeVisible();

  await page.getByRole('button', { name: 'Clear captured messages' }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toBeVisible();
  await dialog.getByRole('button', { name: 'Clear captured messages', exact: true }).click();

  await expect.poll(() => state.requests.some((r) => r.method === 'DELETE')).toBe(true);
  await expect(page.getByText('Cleared 2 runs and 3 calls.')).toBeVisible();
  await expect(page.getByText('No assistant calls have been captured yet.')).toBeVisible();
});

test('the page shows an empty state when capture is off and no runs exist', async ({ page }) => {
  await asAdmin(page, { enabled: false, started_at: null, runs: 0, calls: 0 });
  await page.goto('/#/admin/assistant-debug');
  await expect(page.locator('.debug-status-pill')).toHaveText('Capture is off');
  await expect(
    page.getByText('No captured runs. Turn capture on, ask the assistant a question, then refresh.'),
  ).toBeVisible();
  await expect(page.getByRole('button', { name: 'Turn capture on' })).toBeVisible();
});
