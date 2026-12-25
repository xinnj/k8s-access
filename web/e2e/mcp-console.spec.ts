import { expect, test, type Page, type Route } from '@playwright/test';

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
const clusters = { clusters: [{ id: 'c1', name: 'prod', description: 'Production' }] };
const conv1 = {
  id: 'conv1',
  cluster_id: 'c1',
  cluster_name: 'prod',
  title: 'existing chat',
  status: 'active',
  last_activity_at: '2026-12-04T10:00:00Z',
};

const mcpServers = {
  enabled: true,
  servers: [
    {
      name: 'support',
      description: 'Support agent',
      auto_run: true,
      tools: [
        { name: 'ask_agent', description: 'Ask the agent' },
        { name: 'list_rooms', description: 'List rooms' },
      ],
    },
    {
      name: 'monitoring',
      description: 'Monitoring alerts',
      auto_run: false,
      tools: [{ name: 'get_alerts', description: 'Get open alerts' }],
    },
  ],
};

const storedCall = {
  id: 'mcp-1',
  tool_call_id: 'call-mcp-1',
  server: 'support',
  tool: 'ask_agent',
  arguments: { question: 'What is the deploy status?' },
  auto_run: false,
  status: 'finished',
  is_error: false,
  output: '{"status":"healthy"}',
  output_bytes: 20,
  reason: '',
  created_at: '2026-12-20T10:00:02Z',
  started_at: '2026-12-20T10:00:03Z',
  finished_at: '2026-12-20T10:00:04Z',
};

const storedMessages = [
  {
    ID: 'm1',
    Role: 'user',
    Seq: 1,
    CreatedAt: '2026-12-20T10:00:01Z',
    Content: [{ type: 'text', text: 'check support' }],
  },
  {
    ID: 'm2',
    Role: 'assistant',
    Seq: 2,
    CreatedAt: '2026-12-20T10:00:10Z',
    Content: [
      { Type: 'tool_call', ToolCallID: 'call-mcp-1', ToolName: 'mcp_support_ask_agent', Input: {} },
    ],
  },
  {
    ID: 'm3',
    Role: 'user',
    Seq: 3,
    CreatedAt: '2026-12-20T10:00:10Z',
    Content: [
      { Type: 'tool_result', ToolCallID: 'call-mcp-1', Text: '{"status":"healthy"}' },
    ],
  },
  {
    ID: 'm4',
    Role: 'assistant',
    Seq: 4,
    CreatedAt: '2026-12-20T10:00:11Z',
    Content: [
      { Type: 'tool_call', ToolCallID: 'call-wait', ToolName: 'wait', Input: { seconds: 10 } },
    ],
  },
  {
    ID: 'm5',
    Role: 'user',
    Seq: 5,
    CreatedAt: '2026-12-20T10:00:11Z',
    Content: [{ Type: 'tool_result', ToolCallID: 'call-wait', Text: 'waited 10 seconds' }],
  },
  {
    ID: 'm6',
    Role: 'assistant',
    Seq: 6,
    CreatedAt: '2026-12-20T10:00:12Z',
    Content: [{ Type: 'text', Text: 'Deploy is healthy.' }],
  },
];

type Options = {
  /** Whether the conversation detail now carries the stored MCP call and messages. */
  stored?: () => boolean;
  mcpServers?: unknown;
  decision?: (route: Route) => Promise<void> | void;
};

/**
 * Playwright's route.fulfill sends the whole body at once, so the live SSE stream is
 * shimmed at the fetch boundary. That lets the test hold the stream open after the
 * confirmation event until the decision request arrives, like the portal does.
 */
async function installStreamShim(page: Page) {
  await page.addInitScript(() => {
    const originalFetch = window.fetch.bind(window);
    type Active = {
      url: string;
      body: string;
      push: (chunk: string) => void;
      close: () => void;
    };
    let active: Active | null = null;
    (window as unknown as { __mcpStream: () => Active | null }).__mcpStream = () => active;
    window.fetch = (input: RequestInfo | URL, init?: RequestInit) => {
      const url =
        typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
      if (
        init?.method === 'POST' &&
        url.endsWith('/api/v1/me/assistant/conversations/conv1/messages')
      ) {
        const encoder = new TextEncoder();
        let controller!: ReadableStreamDefaultController<Uint8Array>;
        const stream = new ReadableStream<Uint8Array>({
          start(created) {
            controller = created;
          },
        });
        active = {
          url,
          body: typeof init.body === 'string' ? init.body : '',
          push: (chunk) => controller.enqueue(encoder.encode(chunk)),
          close: () => controller.close(),
        };
        return Promise.resolve(
          new Response(stream, {
            status: 200,
            headers: { 'Content-Type': 'text/event-stream' },
          }),
        );
      }
      return originalFetch(input, init);
    };
  });
}

async function streamReady(page: Page) {
  await page.waitForFunction(() => {
    const win = window as unknown as { __mcpStream?: () => unknown };
    return Boolean(win.__mcpStream?.());
  });
}

async function pushEvent(page: Page, event: unknown) {
  await page.evaluate((payload) => {
    const win = window as unknown as { __mcpStream: () => { push: (chunk: string) => void } };
    win.__mcpStream().push(`data: ${payload}\n\n`);
  }, JSON.stringify(event));
}

async function closeStream(page: Page) {
  await page.evaluate(() => {
    const win = window as unknown as { __mcpStream: () => { close: () => void } };
    win.__mcpStream().close();
  });
}

async function signedIn(page: Page, options: Options = {}) {
  await installStreamShim(page);
  const mcpUrls: string[] = [];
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
  await page.route('**/k8s-access/api/v1/me/assistant/status', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(status) }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/clusters', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(clusters) }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/conversations**', (route) => {
    const request = route.request();
    const pathname = new URL(request.url()).pathname;
    if (request.method() === 'POST' && pathname.endsWith('/conversations')) {
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ conversation: conv1 }),
      });
    }
    if (request.method() === 'GET' && pathname.endsWith('/conversations/conv1')) {
      const stored = options.stored?.() ?? false;
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          conversation: conv1,
          messages: stored ? storedMessages : [],
          tool_runs: [],
          log_searches: [],
          mcp_calls: stored ? [storedCall] : [],
        }),
      });
    }
    return route.fulfill({
      status: 404,
      contentType: 'application/json',
      body: JSON.stringify({ error: 'not found' }),
    });
  });
  await page.route('**/k8s-access/api/v1/me/assistant/clusters/*/mcp-servers', (route) => {
    mcpUrls.push(route.request().url());
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(options.mcpServers ?? mcpServers),
    });
  });
  await page.route(
    '**/k8s-access/api/v1/me/assistant/conversations/*/mcp-calls/*/decision',
    (route) => {
      if (options.decision) return options.decision(route);
      return route.fulfill({ status: 204, body: '' });
    },
  );
  return { mcpUrls };
}

async function openConsole(page: Page) {
  await page.goto('/#/console?cluster=c1&conversation=conv1');
}

test('streams an MCP confirmation, live call cards, wait line and reloads stored cards', async ({
  page,
}) => {
  let stored = false;
  const serversRequest = page.waitForRequest(
    (request) => request.method() === 'GET' && request.url().includes('/mcp-servers'),
  );
  const { mcpUrls } = await signedIn(page, { stored: () => stored });
  await openConsole(page);

  const servers = await serversRequest;
  expect(new URL(servers.url()).pathname).toBe(
    '/k8s-access/api/v1/me/assistant/clusters/c1/mcp-servers',
  );

  const chip = page.locator('.console-mcp-chip');
  await expect(chip).toBeVisible();
  expect(mcpUrls.length).toBeGreaterThan(0);
  await expect(chip).toContainText('MCP');
  await expect(chip.locator('.console-mcp-count')).toHaveText('2');
  await chip.hover();
  const tip = page.locator('.console-mcp-tip');
  await expect(tip).toBeVisible();
  await expect(tip).toContainText('support');
  await expect(tip).toContainText('2 tools');
  await expect(tip).toContainText('auto-run');
  await expect(tip).toContainText('monitoring');
  await expect(tip).toContainText('1 tool');
  await expect(tip).toContainText('asks first');

  await page.getByRole('textbox', { name: /command or question/i }).fill('check support');
  await page.getByRole('button', { name: 'Send' }).click();
  await streamReady(page);
  const sent = await page.evaluate(() => {
    const win = window as unknown as { __mcpStream: () => { body: string; url: string } };
    const stream = win.__mcpStream();
    return { body: stream.body, url: stream.url };
  });
  expect(JSON.parse(sent.body).content).toBe('check support');
  expect(new URL(sent.url, 'http://127.0.0.1').pathname).toBe(
    '/k8s-access/api/v1/me/assistant/conversations/conv1/messages',
  );

  await pushEvent(page, {
    type: 'mcp_confirmation_required',
    conversation_id: 'conv1',
    tool_call_id: 'call-mcp-1',
    mcp_call_id: 'mcp-1',
    server: 'support',
    tool: 'ask_agent',
    arguments: '{"question":"What is the deploy status?"}',
  });

  const confirm = page.locator('.console-mcp-confirm');
  await expect(confirm).toBeVisible();
  await expect(page.getByRole('alertdialog', { name: /MCP/i })).toBeVisible();
  await expect(confirm).toContainText('support');
  await expect(confirm).toContainText('ask_agent');
  await expect(confirm).toContainText('What is the deploy status?');

  const decision = page.waitForRequest(
    (request) =>
      request.method() === 'POST' && request.url().includes('/mcp-calls/mcp-1/decision'),
  );
  await confirm.getByRole('button', { name: 'Approve' }).click();
  const decisionRequest = await decision;
  expect(decisionRequest.postData()).toBe('{"decision":"approve"}');
  await expect(confirm).toHaveCount(0);

  await pushEvent(page, {
    type: 'mcp_call_started',
    tool_call_id: 'call-mcp-1',
    mcp_call_id: 'mcp-1',
    server: 'support',
    tool: 'ask_agent',
    arguments: '{"question":"What is the deploy status?"}',
  });
  await pushEvent(page, {
    type: 'mcp_call_finished',
    tool_call_id: 'call-mcp-1',
    mcp_call_id: 'mcp-1',
    server: 'support',
    tool: 'ask_agent',
    status: 'finished',
    is_error: false,
    output: '{"status":"healthy"}',
    reason: '',
  });

  const card = page.locator('.console-mcp-card', { hasText: 'ask_agent' });
  await expect(card).toBeVisible();
  await expect(card.locator('.console-mcp-server')).toContainText('support');
  await expect(card.locator('.console-mcp-tool')).toHaveText('ask_agent');
  await expect(card.locator('.console-mcp-status')).toHaveText('done');
  const head = card.locator('.console-mcp-head');
  await expect(head).toHaveAttribute('aria-expanded', 'false');
  await head.click();
  await expect(head).toHaveAttribute('aria-expanded', 'true');
  await expect(card).toContainText('What is the deploy status?');
  await expect(card).toContainText('"status":"healthy"');
  await head.click();
  await expect(head).toHaveAttribute('aria-expanded', 'false');
  await expect(card.locator('.console-mcp-body')).toHaveCount(0);

  await pushEvent(page, {
    type: 'wait_finished',
    tool_call_id: 'call-wait',
    seconds: 10,
    status: 'finished',
  });
  await expect(page.locator('.console-wait-line')).toHaveText('waited 10s');

  await pushEvent(page, {
    type: 'mcp_call_started',
    tool_call_id: 'call-mcp-2',
    mcp_call_id: 'mcp-2',
    server: 'monitoring',
    tool: 'get_alerts',
    arguments: '{"service":"api"}',
  });
  await pushEvent(page, {
    type: 'mcp_call_finished',
    tool_call_id: 'call-mcp-2',
    mcp_call_id: 'mcp-2',
    server: 'monitoring',
    tool: 'get_alerts',
    status: 'finished',
    is_error: false,
    output: '{"alerts":["high latency"]}',
    reason: '',
  });
  const alertCard = page.locator('.console-mcp-card', { hasText: 'get_alerts' });
  await expect(alertCard).toBeVisible();
  await expect(alertCard.locator('.console-mcp-status')).toHaveText('done');

  stored = true;
  await pushEvent(page, { type: 'text_delta', text: 'Deploy is healthy.' });
  await pushEvent(page, { type: 'run_finished' });
  await closeStream(page);

  // The reload replaces the live cards with the stored call, collapsed and done.
  await expect(page.locator('.console-mcp-card')).toHaveCount(1);
  const storedCard = page.locator('.console-mcp-card');
  await expect(storedCard.locator('.console-mcp-status')).toHaveText('done');
  await expect(storedCard.locator('.console-mcp-head')).toHaveAttribute('aria-expanded', 'false');
  await expect(storedCard.locator('.console-mcp-body')).toHaveCount(0);
  await expect(page.locator('.console-wait-line')).toHaveText('waited 10s');
  await expect(page.getByText('Deploy is healthy.')).toBeVisible();
  await storedCard.locator('.console-mcp-head').click();
  await expect(storedCard).toContainText('"question": "What is the deploy status?"');
  await expect(storedCard).toContainText('"status":"healthy"');

  // A page reload reads the same stored transcript: still collapsed and done, expanding on click.
  await page.reload();
  await expect(page.locator('.console-mcp-card')).toHaveCount(1);
  const reloaded = page.locator('.console-mcp-card');
  await expect(reloaded.locator('.console-mcp-status')).toHaveText('done');
  await expect(reloaded.locator('.console-mcp-head')).toHaveAttribute('aria-expanded', 'false');
  await expect(reloaded.locator('.console-mcp-body')).toHaveCount(0);
  await expect(page.locator('.console-wait-line')).toHaveText('waited 10s');
  await reloaded.locator('.console-mcp-head').click();
  await expect(reloaded.locator('.console-mcp-head')).toHaveAttribute('aria-expanded', 'true');
  await expect(reloaded).toContainText('What is the deploy status?');
  await expect(reloaded).toContainText('"status":"healthy"');
});

test('allow all similar posts approve_similar for the MCP call', async ({ page }) => {
  await signedIn(page);
  await openConsole(page);
  await page.getByRole('textbox', { name: /command or question/i }).fill('check support');
  await page.getByRole('button', { name: 'Send' }).click();
  await streamReady(page);
  await pushEvent(page, {
    type: 'mcp_confirmation_required',
    conversation_id: 'conv1',
    tool_call_id: 'call-mcp-1',
    mcp_call_id: 'mcp-1',
    server: 'support',
    tool: 'ask_agent',
    arguments: '{"question":"What is the deploy status?"}',
  });
  const confirm = page.locator('.console-mcp-confirm');
  await expect(confirm).toBeVisible();
  const decision = page.waitForRequest(
    (request) =>
      request.method() === 'POST' && request.url().includes('/mcp-calls/mcp-1/decision'),
  );
  await confirm.getByRole('button', { name: 'Allow all similar' }).click();
  const request = await decision;
  expect(request.postData()).toBe('{"decision":"approve_similar"}');
  await expect(confirm).toHaveCount(0);
});

test('denying an MCP call posts deny and shows the denied card', async ({ page }) => {
  await signedIn(page);
  await openConsole(page);
  await page.getByRole('textbox', { name: /command or question/i }).fill('check alerts');
  await page.getByRole('button', { name: 'Send' }).click();
  await streamReady(page);

  await pushEvent(page, {
    type: 'mcp_confirmation_required',
    conversation_id: 'conv1',
    tool_call_id: 'call-deny',
    mcp_call_id: 'mcp-deny',
    server: 'monitoring',
    tool: 'get_alerts',
    arguments: '{"service":"api"}',
  });
  const confirm = page.locator('.console-mcp-confirm');
  await expect(confirm).toBeVisible();
  await expect(confirm).toContainText('monitoring');
  await expect(confirm).toContainText('get_alerts');

  const decision = page.waitForRequest(
    (request) =>
      request.method() === 'POST' && request.url().includes('/mcp-calls/mcp-deny/decision'),
  );
  await confirm.getByRole('button', { name: 'Deny' }).click();
  const request = await decision;
  expect(request.postData()).toBe('{"decision":"deny"}');
  await expect(confirm).toHaveCount(0);

  await pushEvent(page, {
    type: 'mcp_call_finished',
    tool_call_id: 'call-deny',
    mcp_call_id: 'mcp-deny',
    server: 'monitoring',
    tool: 'get_alerts',
    status: 'denied',
    is_error: false,
    output: '',
    reason: 'denied',
  });
  const card = page.locator('.console-mcp-card', { hasText: 'get_alerts' });
  await expect(card.locator('.console-mcp-status')).toHaveText('denied');
  await card.locator('.console-mcp-head').click();
  await expect(card.locator('.console-mcp-reason')).toHaveText('denied');

  await pushEvent(page, { type: 'run_finished' });
  await closeStream(page);
});

test('a decision conflict keeps the confirmation card and shows the error', async ({ page }) => {
  await signedIn(page, {
    decision: (route) =>
      route.fulfill({
        status: 409,
        contentType: 'application/json',
        body: JSON.stringify({ error: 'no pending confirmation' }),
      }),
  });
  await openConsole(page);
  await page.getByRole('textbox', { name: /command or question/i }).fill('check alerts');
  await page.getByRole('button', { name: 'Send' }).click();
  await streamReady(page);

  await pushEvent(page, {
    type: 'mcp_confirmation_required',
    conversation_id: 'conv1',
    tool_call_id: 'call-conflict',
    mcp_call_id: 'mcp-conflict',
    server: 'monitoring',
    tool: 'get_alerts',
    arguments: '{"service":"api"}',
  });
  const confirm = page.locator('.console-mcp-confirm');
  await expect(confirm).toBeVisible();
  await confirm.getByRole('button', { name: 'Approve' }).click();
  await expect(page.getByText('no pending confirmation')).toBeVisible();
  await expect(confirm).toBeVisible();
  await expect(confirm.getByRole('button', { name: 'Approve' })).toBeEnabled();
  await closeStream(page);
});

test('the MCP chip is hidden without effective servers', async ({ page }) => {
  await signedIn(page, { mcpServers: { enabled: false, servers: [] } });
  await openConsole(page);
  await expect(page.locator('.console-convo-row')).toBeVisible();
  await expect(page.locator('.console-mcp-chip')).toHaveCount(0);
});
