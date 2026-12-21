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

const clusters = {
  clusters: [
    { id: 'c1', name: 'prod', description: 'Production' },
    { id: 'c2', name: 'staging', description: 'Staging' },
  ],
};

const accessClusters = {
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
      grants: [{ group: 'platform', profile: 'read', namespaces: ['*'] }],
      kubeconfigs: [],
    },
    {
      id: 'c2',
      name: 'staging',
      description: 'Staging',
      access_mode: 'direct',
      validation_state: 'Ready',
      disabled: false,
      has_access: true,
      can_create: true,
      grants: [{ group: 'platform', profile: 'read', namespaces: ['*'] }],
      kubeconfigs: [],
    },
  ],
  orphaned_clusters: [],
};

type Fixtures = Record<string, unknown>;

async function signedIn(page: Page, fixtures: Fixtures = {}) {
  await page.route('**/k8s-access/api/v1/me', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(me) }),
  );
  await page.route('**/k8s-access/api/v1/me/access', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(accessClusters),
    }),
  );
  const all: Fixtures = {
    '/api/v1/me/assistant/status': status,
    '/api/v1/me/assistant/clusters': clusters,
    '/api/v1/me/assistant/conversations': { conversations: [] },
    ...fixtures,
  };
  for (const [path, body] of Object.entries(all)) {
    await page.route(`**/k8s-access${path}**`, (route) =>
      route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(body) }),
    );
  }
}

test('the console uses the full workspace width on a wide screen', async ({ page }) => {
  await page.setViewportSize({ width: 1920, height: 1080 });
  await signedIn(page, {
    '/api/v1/me/assistant/conversations': {
      conversations: [
        {
          id: 'conv1',
          cluster_id: 'c1',
          cluster_name: 'prod',
          title: 'layout',
          status: 'active',
          last_activity_at: '2026-12-04T10:00:00Z',
        },
      ],
    },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  // The old shell capped every page at 1440px; at 1920 the console must use the rest.
  const width = await page
    .locator('.app-content-cluster')
    .evaluate((element) => element.getBoundingClientRect().width);
  expect(width).toBeGreaterThan(1500);
});

test('an assistant answer stays a readable column on a wide screen', async ({ page }) => {
  await page.setViewportSize({ width: 1920, height: 1080 });
  await signedIn(page, {
    '/api/v1/me/assistant/conversations': { conversations: [conv1] },
  });
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        conversation: conv1,
        messages: [
          {
            ID: 'm1', Role: 'assistant', Seq: 1, CreatedAt: '2026-12-04T10:00:00Z',
            Content: [{ type: 'text', Text: 'word '.repeat(300) }],
          },
        ],
        tool_runs: [],
      }),
    }),
  );
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const answer = page.locator('.console-answer').first();
  await expect(answer).toBeVisible();
  const width = await answer.evaluate((element) => element.getBoundingClientRect().width);
  // Full width for command cards, but prose stops at 960px; 86% of the thread would be
  // roughly 1160px here.
  expect(width).toBeLessThan(1000);
});

test('shows clusters in the sidebar and opens the routed one', async ({ page }) => {
  await signedIn(page);
  const conversations = page.waitForRequest(
    (request) =>
      request.method() === 'GET' &&
      request.url().includes('/api/v1/me/assistant/conversations') &&
      request.url().includes('cluster_id=c1'),
  );
  await page.goto('/#/console?cluster=c1');
  expect((await conversations).url()).toContain('cluster_id=c1');

  // One Clusters group; the selected cluster is marked in place.
  await expect(page.getByRole('menuitem', { name: /prod/i })).toBeVisible();
  await expect(page.getByRole('menuitem', { name: /staging/i })).toBeVisible();
  await expect(page.getByRole('menuitem', { name: /prod/i })).toHaveClass(
    /ant-menu-item-selected/,
  );
});

test('switching clusters in the sidebar re-queries that cluster and updates the URL', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1');
  const staging = page.getByRole('menuitem', { name: /staging/i });
  await expect(staging).toBeVisible();
  const switched = page.waitForRequest(
    (request) => request.url().includes('/conversations?cluster_id=c2'),
  );
  await staging.click();
  expect((await switched).url()).toContain('cluster_id=c2');
  await expect(page).toHaveURL(/\/cluster\/c2/);
});

test('a narrow window does not leave the cluster list floating as a popup', async ({ page }) => {
  // Opening the workspace in a narrow window collapses the sider to width 0. The cluster
  // list must not then float over the page without a visible trigger.
  await signedIn(page);
  await page.setViewportSize({ width: 800, height: 800 });
  await page.goto('/#/console?cluster=c1');
  await expect(page.locator('.ant-layout-sider')).toHaveClass(/ant-layout-sider-collapsed/);
  // Wait until the cluster data has rendered; before that there is nothing to pop up.
  await expect(page.locator('.cluster-strip')).toContainText('prod');

  await expect(page.locator('.ant-menu-submenu-popup:visible')).toHaveCount(0);

  // The mobile bar's toggle still opens the sidebar, with the cluster list inside it.
  await page.locator('.mobile-bar').getByRole('button').first().click();
  await expect(page.getByRole('menuitem', { name: /prod/i })).toBeVisible();
});

test('the sidebar lists clusters without conversation counts', async ({ page }) => {
  const conv = {
    cluster_name: 'prod',
    title: 'chat',
    status: 'active',
    last_activity_at: '2026-12-04T10:00:00Z',
  };
  await signedIn(page, {
    '/api/v1/me/assistant/conversations': {
      conversations: [
        { ...conv, id: 'a1', cluster_id: 'c1' },
        { ...conv, id: 'a2', cluster_id: 'c1' },
        { ...conv, id: 'a3', cluster_id: 'c2', cluster_name: 'staging' },
      ],
    },
  });
  await page.goto('/#/console?cluster=c1');
  const prod = page.getByRole('menuitem', { name: /prod/i });
  const staging = page.getByRole('menuitem', { name: /staging/i });
  await expect(prod).toBeVisible();
  await expect(staging).toBeVisible();
  await expect(page.locator('.console-nav-count')).toHaveCount(0);
  await expect(prod).not.toContainText('2');
  await expect(staging).not.toContainText('1');
});

test('hides the Console tab when the console is not configured', async ({ page }) => {
  await signedIn(page, {
    '/api/v1/me/assistant/status': {
      enabled: false,
      configured: false,
      console_available: false,
      ai_enabled: false,
    },
  });
  await page.goto('/#/cluster/c1');
  await expect(page.getByRole('tab', { name: 'Console' })).toHaveCount(0);
  await expect(page.getByRole('tab', { name: 'Access' })).toBeVisible();
});

test('keeps the Console tab when AI is off', async ({ page }) => {
  // The console runs typed commands without the LLM, so AI being off must not hide it.
  await signedIn(page, {
    '/api/v1/me/assistant/status': {
      enabled: false,
      configured: true,
      console_available: true,
      ai_enabled: false,
    },
  });
  await page.goto('/#/cluster/c1');
  await expect(page.getByRole('tab', { name: 'Console' })).toBeVisible();
});

test('shows a setup hint when the console is unavailable and no cluster can host it', async ({ page }) => {
  await signedIn(page, {
    '/api/v1/me/assistant/status': {
      enabled: false,
      configured: false,
      console_available: false,
      ai_enabled: false,
    },
  });
  // No accessible cluster: the bare console falls back to My kubeconfigs.
  await page.route('**/k8s-access/api/v1/me/access', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ clusters: [], orphaned_clusters: [] }),
    }),
  );
  // The configure link is admin-only; override the signed-in user for this test.
  await page.route('**/k8s-access/api/v1/me', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ ...me, user: { ...me.user, is_admin: true } }),
    }),
  );
  await page.goto('/#/console');
  await expect(page).toHaveURL(/#\/access$/);
  await expect(page.getByText(/console is not configured/i)).toBeVisible();
  await expect(page.getByRole('link', { name: /configure the ai provider/i })).toHaveAttribute(
    'href',
    '#/settings/ai-provider',
  );
});

test('routes a command to the console endpoint', async ({ page }) => {
  await signedIn(page, {
    '/api/v1/me/assistant/conversations': {
      conversations: [
        {
          id: 'conv1',
          cluster_id: 'c1',
          cluster_name: 'prod',
          title: 'existing chat',
          status: 'active',
          last_activity_at: '2026-12-04T10:00:00Z',
        },
      ],
    },
  });
  await page.route('**/k8s-access/api/v1/me/assistant/console/messages', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'text/event-stream',
      body: 'data: {"type":"command_finished","exit_code":0}\n\n',
    }),
  );
  await page.goto('/#/console?cluster=c1');
  const sent = page.waitForRequest(
    (request) =>
      request.method() === 'POST' &&
      request.url().includes('/api/v1/me/assistant/console/messages'),
  );
  await page.getByRole('textbox', { name: /command or question/i }).fill('kubectl get pods');
  await page.getByRole('button', { name: 'Run' }).click();
  const body = JSON.parse((await sent).postData() || '{}');
  expect(body.content).toBe('kubectl get pods');
  expect(body.conversation_id).toBe('conv1');
});

test('routes a question to the chat endpoint', async ({ page }) => {
  await signedIn(page, {
    '/api/v1/me/assistant/conversations': {
      conversations: [
        {
          id: 'conv1',
          cluster_id: 'c1',
          cluster_name: 'prod',
          title: 'existing chat',
          status: 'active',
          last_activity_at: '2026-12-04T10:00:00Z',
        },
      ],
    },
  });
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1/messages', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'text/event-stream',
      body: 'data: {"type":"text_delta","text":"hi"}\n\n',
    }),
  );
  let consoleCalled = false;
  await page.route('**/k8s-access/api/v1/me/assistant/console/messages', (route) => {
    consoleCalled = true;
    return route.fulfill({ status: 500, body: 'should not be called' });
  });
  await page.goto('/#/console?cluster=c1');
  const sent = page.waitForRequest(
    (request) =>
      request.method() === 'POST' &&
      request.url().includes('/assistant/conversations/conv1/messages'),
  );
  await page.getByRole('textbox', { name: /command or question/i }).fill('why is it crashing?');
  await page.getByRole('button', { name: 'Send' }).click();
  const body = JSON.parse((await sent).postData() || '{}');
  expect(body.content).toBe('why is it crashing?');
  expect(consoleCalled).toBe(false);
});

test('Enter sends, while Shift+Enter and Alt+Enter insert a line', async ({ page }) => {
  await signedIn(page, {
    '/api/v1/me/assistant/conversations': {
      conversations: [
        {
          id: 'conv1',
          cluster_id: 'c1',
          cluster_name: 'prod',
          title: 'existing chat',
          status: 'active',
          last_activity_at: '2026-12-04T10:00:00Z',
        },
      ],
    },
  });
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1/messages', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'text/event-stream',
      body: 'data: {"type":"text_delta","text":"hi"}\n\n',
    }),
  );
  await page.goto('/#/console?cluster=c1');
  const box = page.getByRole('textbox', { name: /command or question/i });

  await box.fill('first line');
  await box.press('Shift+Enter');
  await box.type('second line');
  await expect(box).toHaveValue('first line\nsecond line');

  // Option+Enter is Alt+Enter on macOS; both are line breaks, not sends.
  await box.press('Alt+Enter');
  await box.type('third line');
  await expect(box).toHaveValue('first line\nsecond line\nthird line');

  const sent = page.waitForRequest(
    (request) =>
      request.method() === 'POST' &&
      request.url().includes('/assistant/conversations/conv1/messages'),
  );
  await box.press('Enter');
  const body = JSON.parse((await sent).postData() || '{}');
  expect(body.content).toBe('first line\nsecond line\nthird line');
});

test('disables Send for a question while AI is off', async ({ page }) => {
  await signedIn(page, {
    '/api/v1/me/assistant/status': {
      enabled: false,
      configured: true,
      console_available: true,
      ai_enabled: false,
    },
    '/api/v1/me/assistant/conversations': {
      conversations: [
        {
          id: 'conv1',
          cluster_id: 'c1',
          cluster_name: 'prod',
          title: 'existing chat',
          status: 'active',
          last_activity_at: '2026-12-04T10:00:00Z',
        },
      ],
    },
  });
  let posted = false;
  await page.route('**/k8s-access/api/v1/me/assistant/**/messages', (route) => {
    posted = true;
    return route.fulfill({ status: 500, body: 'should not be called' });
  });
  await page.goto('/#/console?cluster=c1');
  const box = page.getByRole('textbox', { name: /command or question/i });
  await box.fill('why is it crashing?');
  // The chip already says AI is off; a long hint under the box is noise.
  await expect(page.locator('.console-composer .ant-alert')).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Send' })).toBeDisabled();
  expect(posted).toBe(false);
  // A command is still accepted in the same box.
  await page.getByRole('textbox', { name: /command or question/i }).fill('kubectl get pods');
  await expect(page.getByRole('button', { name: 'Run' })).toBeEnabled();
});

test('the mode chip says AI is off when questions cannot be sent', async ({ page }) => {
  await signedIn(page, {
    '/api/v1/me/assistant/status': {
      enabled: false,
      configured: true,
      console_available: true,
      ai_enabled: false,
    },
  });
  await page.goto('/#/console?cluster=c1');
  const box = page.getByRole('textbox', { name: /command or question/i });
  // With AI off, the chip must not invite a question it cannot send.
  await expect(page.getByText('AI off — commands only')).toBeVisible();
  await box.fill('why is it crashing?');
  await expect(page.getByText('AI off — commands only')).toBeVisible();
  // A typed command still gets the command mode.
  await box.fill('kubectl get pods');
  await expect(page.getByText(/Command · runs directly, no AI/)).toBeVisible();
});

test('the mode chip follows the input', async ({ page }) => {
  await signedIn(page, {
    '/api/v1/me/assistant/conversations': { conversations: [] },
  });
  await page.goto('/#/console?cluster=c1');
  const box = page.getByRole('textbox', { name: /command or question/i });
  await box.fill('kubectl get pods');
  await expect(page.getByText(/Command · runs directly, no AI/)).toBeVisible();
  await expect(page.getByRole('button', { name: 'Run' })).toBeVisible();
  await box.fill('why is it crashing?');
  await expect(page.getByText(/Ask the AI/)).toBeVisible();
  await expect(page.getByRole('button', { name: 'Send' })).toBeVisible();
});

// ---- the composer mode chip carries AI, the list header stays clean ----

test('the composer mode chip carries the AI state and the list header has no chips', async ({
  page,
}) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1');
  await expect(page.locator('.console-mode')).toHaveText('Ask the AI');
  // The list header holds only the title row: AI, Logs, Skills and MCP are composer chips.
  await expect(page.locator('.console-list-label .console-logs-chip')).toHaveCount(0);
  await expect(page.locator('.console-list-label .console-skills-chip')).toHaveCount(0);
  await expect(page.locator('.console-list-label .console-mcp-chip')).toHaveCount(0);
  await expect(page.locator('.cluster-strip')).toContainText('prod');
});

test('the conversation list marks the open conversation', async ({ page }) => {
  await signedIn(page, {
    '/api/v1/me/assistant/conversations': {
      conversations: [
        {
          id: 'conv1',
          cluster_id: 'c1',
          cluster_name: 'prod',
          title: 'existing chat',
          status: 'active',
          last_activity_at: '2026-12-04T10:00:00Z',
        },
      ],
    },
    '/api/v1/me/assistant/conversations/conv1': {
      conversation: {
        id: 'conv1',
        cluster_id: 'c1',
        cluster_name: 'prod',
        title: 'existing chat',
        status: 'active',
        last_activity_at: '2026-12-04T10:00:00Z',
      },
      messages: [],
      tool_runs: [],
    },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const selected = page.locator('.console-convo-row.selected');
  await expect(selected.getByText('existing chat', { exact: true })).toBeVisible();
});

test('an untitled conversation is labeled Untitled in the list', async ({ page }) => {
  const untitled = {
    id: 'conv1',
    cluster_id: 'c1',
    cluster_name: 'prod',
    title: '',
    status: 'active',
    last_activity_at: '2026-12-04T10:00:00Z',
  };
  await signedIn(page, {
    '/api/v1/me/assistant/conversations': { conversations: [untitled] },
    '/api/v1/me/assistant/conversations/conv1': {
      conversation: untitled,
      messages: [],
      tool_runs: [],
    },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.locator('.console-convo-title', { hasText: 'Untitled' })).toBeVisible();
});

test('a conversation names itself from the first question without a reload', async ({ page }) => {
  let title = '';
  const untitled = {
    id: 'conv1',
    cluster_id: 'c1',
    cluster_name: 'prod',
    title: '',
    status: 'active',
    last_activity_at: '2026-12-04T10:00:00Z',
  };
  await signedIn(page, {
    '/api/v1/me/assistant/conversations': { conversations: [untitled] },
  });
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ conversation: { ...untitled, title }, messages: [], tool_runs: [] }),
    }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1/messages', (route) => {
    title = 'why is it crashing?';
    return route.fulfill({
      status: 200,
      contentType: 'text/event-stream',
      body: 'data: {"type":"run_finished"}\n\n',
    });
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.locator('.console-convo-title', { hasText: 'Untitled' })).toBeVisible();
  await page.getByRole('textbox', { name: /command or question/i }).fill('why is it crashing?');
  await page.getByRole('button', { name: 'Send' }).click();
  // The server names the conversation when it stores the turn; the page takes the new
  // title from the refreshed detail, so the list label needs no manual reload.
  await expect(page.locator('.console-convo-title', { hasText: 'why is it crashing?' })).toBeVisible();
});

// ---- a run the server finishes must appear without a manual reload ----

const conv1 = {
  id: 'conv1',
  cluster_id: 'c1',
  cluster_name: 'prod',
  title: 'existing chat',
  status: 'active',
  last_activity_at: '2026-12-04T10:00:00Z',
};

const storedRun = {
  ID: 'run1',
  Command: 'kubectl get pods',
  Classification: 'read_only',
  Mode: 'display',
  Initiator: 'user',
  Status: 'finished',
  ExitCode: 0,
  Output: 'NAME READY\napi-1 1/1',
  OutputBytes: 20,
  OutputLines: 2,
  Sensitive: false,
};

test('shows the finished command in the transcript', async ({ page }) => {
  // The reported bug: the command ran, the server stored it, and the page never reloaded,
  // so it looked as if the input had not been sent at all.
  await signedIn(page, { '/api/v1/me/assistant/conversations': { conversations: [conv1] } });
  let detailCalls = 0;
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1', (route) => {
    detailCalls += 1;
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        conversation: conv1,
        messages: [],
        tool_runs: detailCalls > 1 ? [storedRun] : [],
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/me/assistant/console/messages', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'text/event-stream',
      body: 'data: {"type":"command_finished","exit_code":0}\n\n',
    }),
  );

  await page.goto('/#/console?cluster=c1');
  await page.getByRole('textbox', { name: /command or question/i }).fill('kubectl get pods');
  await page.getByRole('button', { name: 'Run' }).click();
  await expect(page.locator('div.cmd')).toHaveCount(1);
  await expect(page.getByText('NAME READY')).toBeVisible();
  expect(detailCalls).toBeGreaterThan(1);
});

test('opens the conversation a first command starts', async ({ page }) => {
  // With no conversation open the console creates one before the first command, so the
  // live card and the URL exist from the start.
  await signedIn(page, { '/api/v1/me/assistant/conversations': { conversations: [] } });
  await page.route(/assistant\/conversations$/, (route) => {
    if (route.request().method() === 'POST') {
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ conversation: conv1 }),
      });
    }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ conversations: [] }),
    });
  });
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ conversation: conv1, messages: [], tool_runs: [storedRun] }),
    }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/console/messages', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'text/event-stream',
      body: 'data: {"type":"command_finished","exit_code":0}\n\n',
    }),
  );

  await page.goto('/#/console?cluster=c1');
  await page.getByRole('textbox', { name: /command or question/i }).fill('kubectl get pods');
  await page.getByRole('button', { name: 'Run' }).click();
  await expect(page).toHaveURL(/conversation=conv1/);
  await expect(page.locator('div.cmd')).toHaveCount(1);
});

test('switching clusters renders the new console without a reload', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/cluster/c1/console');
  await expect(page.getByRole('textbox', { name: /command or question/i })).toBeVisible();
  await expect(page.locator('.console-empty')).toBeVisible();

  await page.getByRole('menuitem', { name: /staging/i }).click();
  await expect(page).toHaveURL(/\/cluster\/c2/);
  await expect(page.getByRole('textbox', { name: /command or question/i })).toBeVisible({
    timeout: 10_000,
  });
  await expect(page.locator('.console-empty')).toBeVisible();
});

