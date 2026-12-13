import { expect, test, type Page } from '@playwright/test';

const me = {
  user: {
    id: 'u1',
    email: 'alex@example.com',
    display_name: 'Alex Morgan',
    enabled: true,
    is_admin: false,
    must_change_password: false,
    sso_linked: false,
  },
  groups: ['platform'],
  auth_method: 'local',
};

const status = { enabled: true, configured: true, console_available: true, ai_enabled: true };

const conv1 = {
  id: 'conv1',
  cluster_id: 'c1',
  cluster_name: 'prod',
  title: 'existing chat',
  status: 'active',
  last_activity_at: '2026-12-04T10:00:00Z',
};

const clusters = {
  clusters: [
    { id: 'c1', name: 'prod', description: 'Production', logs_available: true },
    { id: 'c2', name: 'staging', description: 'Staging', logs_available: false },
  ],
};

const logSummary = 'namespace=my pod=api-* last 15m | query: error';
const logOutput = [
  '2026-12-11T10:00:00Z ERROR dial tcp 10.0.0.7:5432: connect: connection refused',
  '2026-12-11T10:00:01Z INFO retrying in 2s',
].join('\n');

// The portal serializes log searches through a purpose-built response, so the keys are
// snake_case (unlike the Go-named tool run fields).
const storedSearch = {
  id: 'ls1',
  tool_call_id: 'call_logs',
  query: { namespaces: ['my'], query: 'error' },
  summary: logSummary,
  mode: 'sample',
  status: 'finished',
  total_hits: 42,
  returned_hits: 20,
  truncated: false,
  output: logOutput,
  created_at: '2026-12-04T10:00:02Z',
  finished_at: '2026-12-04T10:00:03Z',
};

const emptyDetail = { conversation: conv1, messages: [], tool_runs: [], log_searches: [] };

type Fixtures = Record<string, unknown>;

async function signedIn(page: Page, fixtures: Fixtures = {}) {
  await page.route('**/k8s-access/api/v1/me', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(me) }),
  );
  await page.route('**/k8s-access/api/v1/me/access', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        clusters: [
          {
            id: 'c1',
            name: 'prod',
            description: 'Production',
            access_mode: 'direct',
            validation_state: 'Ready',
            disabled: false,
            has_access: true,
            can_create: true,
            grants: [],
            kubeconfigs: [],
          },
        ],
        orphaned_clusters: [],
      }),
    }),
  );
  const all: Fixtures = {
    '/api/v1/me/assistant/status': status,
    '/api/v1/me/assistant/clusters': clusters,
    // Longest path last: Playwright uses the most recently registered matching route,
    // and the list path is a prefix of the detail path.
    '/api/v1/me/assistant/conversations': { conversations: [conv1] },
    '/api/v1/me/assistant/conversations/conv1': emptyDetail,
    ...fixtures,
  };
  for (const [path, body] of Object.entries(all)) {
    await page.route(`**/k8s-access${path}**`, (route) =>
      route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(body) }),
    );
  }
}

test('a question streams a log search card', async ({ page }) => {
  await signedIn(page);

  // The detail reload after the stream proves the stored row; gate it so the live card is
  // asserted on its own, then release it and check the stored row replaces rather than
  // duplicates the live one.
  let posted = false;
  let releaseDetail: () => void = () => {};
  const detailGate = new Promise<void>((resolve) => {
    releaseDetail = resolve;
  });
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1', async (route) => {
    if (posted) await detailGate;
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        conversation: conv1,
        messages: [],
        tool_runs: [],
        log_searches: posted ? [storedSearch] : [],
      }),
    });
  });
  const started = JSON.stringify({
    type: 'log_search_started',
    tool_call_id: 'call_logs',
    log_search_id: 'ls1',
    purpose: 'Find the checkout errors',
    summary: logSummary,
  });
  const finished = JSON.stringify({
    type: 'log_search_finished',
    tool_call_id: 'call_logs',
    log_search_id: 'ls1',
    status: 'finished',
    summary: logSummary,
    total_hits: 42,
    output: logOutput,
  });
  await page.route(
    '**/k8s-access/api/v1/me/assistant/conversations/conv1/messages',
    (route) => {
      posted = true;
      return route.fulfill({
        status: 200,
        contentType: 'text/event-stream',
        body:
          `data: ${started}\n\n` +
          `data: ${finished}\n\n` +
          'data: {"type":"text_delta","text":"The api pod cannot reach the database."}\n\n' +
          'data: {"type":"run_finished"}\n\n',
      });
    },
  );

  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const question = 'why is the api failing?';
  const sent = page.waitForRequest(
    (request) =>
      request.method() === 'POST' &&
      request.url().includes('/api/v1/me/assistant/conversations/conv1/messages'),
  );
  await page.getByRole('textbox', { name: /command or question/i }).fill(question);
  await page.getByRole('button', { name: 'Send' }).click();

  const body = JSON.parse((await sent).postData() || '{}');
  expect(body.content).toBe(question);
  // The browser sends its own IANA zone so the assistant can phrase log times locally.
  expect(typeof body.timezone).toBe('string');
  expect(body.timezone.length).toBeGreaterThan(0);
  expect(() => new Intl.DateTimeFormat('en-US', { timeZone: body.timezone })).not.toThrow();

  // The card comes from the stream events, before the stored row is fetched.
  const card = page.locator('.log-search');
  await expect(card).toBeVisible();
  await expect(card.getByText('Log search')).toBeVisible();
  await expect(card.getByText('42 hits')).toBeVisible();
  await expect(card).toContainText('ERROR dial tcp 10.0.0.7:5432');
  await expect(card).toContainText(logSummary);

  // The purpose sentence rides on the started event, so the live card has a step even
  // before any tool-call message is stored.
  const trace = page.getByRole('button', { name: '1 step' });
  await expect(trace).toBeVisible();
  await trace.click();
  await expect(page.getByText('Find the checkout errors')).toBeVisible();

  releaseDetail();
  // Once the reload lands, the stored row replaces the live card in place.
  await expect(card).toHaveCount(1);
  await expect(card.getByText('42 hits')).toBeVisible();
});

test('a stored log search survives a reload', async ({ page }) => {
  let stored = false;
  await signedIn(page);
  // Register after signedIn so this handler wins over the empty default detail.
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        conversation: conv1,
        messages: [],
        tool_runs: [],
        log_searches: stored ? [storedSearch] : [],
      }),
    }),
  );

  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.getByRole('textbox', { name: /command or question/i })).toBeVisible();
  await expect(page.locator('.log-search')).toHaveCount(0);

  stored = true;
  await page.reload();
  const card = page.locator('.log-search');
  await expect(card).toBeVisible();
  await expect(card.getByText('Log search')).toBeVisible();
  await expect(card.getByText('42 hits')).toBeVisible();
  await expect(card).toContainText('connection refused');
});

test('inline search finds a log line and opens its card', async ({ page }) => {
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': {
      conversation: conv1,
      messages: [],
      tool_runs: [],
      log_searches: [storedSearch],
    },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const card = page.locator('.log-search');
  await expect(card).toBeVisible();
  // The collapsed card highlights nothing yet.
  await expect(card.locator('mark.search-hit')).toHaveCount(0);

  await page.keyboard.press('Control+f');
  await expect(
    page.getByRole('textbox', { name: /search this conversation/i }),
  ).toBeFocused();
  await page.keyboard.type('connection refused');

  await expect(page.locator('.console-search-count')).toHaveText('1 / 1');
  // A matching card renders expanded so its line is readable without another click.
  await expect(card.locator('.cmd-out')).toHaveClass(/open/);
  await expect(card.locator('mark.search-current')).toHaveCount(1);
});

test('Expand widens a sideways-cut log card and Collapse restores the column', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1680, height: 900 });
  // 400 monospace characters cannot fit the 960px column, so the box clips sideways and
  // offers Expand even though nothing is hidden vertically.
  const long = 'x'.repeat(400);
  const wideSearch = {
    ...storedSearch,
    id: 'ls-wide',
    output: `2026-12-11T10:00:00Z ${long}`,
    total_hits: 1,
  };
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': {
      conversation: conv1,
      messages: [],
      tool_runs: [],
      log_searches: [wideSearch],
    },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');

  const card = page.locator('.log-search');
  await expect(card).toBeVisible();
  await expect(page.getByRole('button', { name: 'Expand' })).toBeVisible();
  const thread = await page.locator('.console-thread').boundingBox();
  const before = await card.boundingBox();
  expect(before!.width).toBeCloseTo(thread!.width, 0);

  await page.getByRole('button', { name: 'Expand', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Collapse', exact: true })).toBeVisible();
  await expect(card).toHaveClass(/cmd-wide/);
  const after = await card.boundingBox();
  const scroller = await page.locator('.console-thread-scroll').evaluate((el) => ({
    clientWidth: el.clientWidth,
    left: el.getBoundingClientRect().left,
  }));
  // The expanded card uses the transcript's full width, not the 960px column.
  expect(after!.width).toBeCloseTo(scroller.clientWidth, 0);
  expect(after!.width).toBeGreaterThan(before!.width + 100);
  expect(after!.x).toBeCloseTo(scroller.left, 0);

  await page.getByRole('button', { name: 'Collapse', exact: true }).click();
  await expect(card).not.toHaveClass(/cmd-wide/);
  const collapsed = await card.boundingBox();
  expect(collapsed!.width).toBeCloseTo(960, 0);
  expect(collapsed!.width).toBeCloseTo(before!.width, 0);
});

test('the Logs chip marks a cluster with a log source', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1');
  const chip = page.locator('.console-logs-chip');
  await expect(chip).toBeVisible();
  await expect(chip).toHaveText('Logs');
});

test('a cluster without a log source shows no Logs chip', async ({ page }) => {
  await signedIn(page, {
    '/api/v1/me/assistant/clusters': {
      clusters: [{ id: 'c1', name: 'prod', description: 'Production', logs_available: false }],
    },
  });
  await page.goto('/#/console?cluster=c1');
  await expect(page.locator('.cluster-strip')).toContainText('prod');
  await expect(page.locator('.console-logs-chip')).toHaveCount(0);
});
