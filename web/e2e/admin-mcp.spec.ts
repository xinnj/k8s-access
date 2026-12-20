import { expect, test, type Page } from '@playwright/test';

const adminUser = {
  user: {
    id: 'u1',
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

type MCPHeaderFixture = { name: string; hint: string };
type MCPToolFixture = {
  name: string;
  provider_name: string;
  description: string;
  read_only: boolean;
};
type MCPOverrideFixture = { id: string; name: string; included: boolean };
type MCPServerFixture = {
  id: string;
  name: string;
  description: string;
  url: string;
  enabled: boolean;
  global: boolean;
  auto_run: boolean;
  headers: MCPHeaderFixture[];
  tools: MCPToolFixture[];
  overrides: MCPOverrideFixture[];
  created_at: string;
  updated_at: string;
};

function mcpTool(name: string, description: string, readOnly = false): MCPToolFixture {
  return {
    name,
    provider_name: `mcp_partner_${name}`,
    description,
    read_only: readOnly,
  };
}

function initialServers(): MCPServerFixture[] {
  return [
    {
      id: 'm1',
      name: 'support',
      description: 'Meeting troubleshooting and attendance lookup through the support assistant.',
      url: 'https://example.Bearerlab.co/mcp/teams/support',
      enabled: true,
      global: false,
      auto_run: true,
      headers: [{ name: 'Authorization', hint: 'Bearer ••••••••••••4f9a' }],
      tools: [
        mcpTool('ask_agent', 'Submit a question or follow-up; returns a responseId and status.'),
        mcpTool('get_agent_response', 'Read the answer for a responseId. Poll again while in progress.'),
      ],
      overrides: [{ id: 'c-prod', name: 'prod', included: true }],
      created_at: '2026-12-19T09:00:00Z',
      updated_at: '2026-12-19T10:00:00Z',
    },
    {
      id: 'm2',
      name: 'monitoring',
      description: 'Grafana dashboards and Prometheus queries for the shared monitoring stack.',
      url: 'https://mcp.monitoring.internal/mcp',
      enabled: true,
      global: true,
      auto_run: false,
      headers: [],
      tools: [
        mcpTool('query_prometheus', 'Run a PromQL query.', true),
        mcpTool('list_dashboards', 'List Grafana dashboards.', true),
        mcpTool('get_dashboard', 'Read one Grafana dashboard.', true),
        mcpTool('list_alerts', 'List firing alerts.', true),
        mcpTool('get_alert', 'Read one alert rule.', true),
      ],
      overrides: [{ id: 'c-staging', name: 'staging', included: false }],
      created_at: '2026-12-19T09:00:00Z',
      updated_at: '2026-12-19T10:00:00Z',
    },
    {
      id: 'm3',
      name: 'docs-search',
      description: 'Search internal runbooks and design docs.',
      url: 'https://mcp.docs.internal/mcp',
      enabled: false,
      global: false,
      auto_run: false,
      headers: [],
      tools: [
        mcpTool('search_docs', 'Search runbooks and design docs.', true),
        mcpTool('get_doc', 'Read one document.', true),
        mcpTool('list_spaces', 'List documentation spaces.', true),
      ],
      overrides: [],
      created_at: '2026-12-19T09:00:00Z',
      updated_at: '2026-12-19T10:00:00Z',
    },
  ];
}

type ApiErrorFixture = { status: number; message: string };

/**
 * Serves the admin MCP pages with stateful mocks. Every mutating request body is recorded
 * so the tests can assert exact URLs and payloads.
 */
async function asAdmin(page: Page) {
  const state = {
    servers: initialServers(),
    creates: [] as { body: Record<string, unknown> }[],
    saves: [] as { id: string; body: Record<string, unknown> }[],
    settingsPuts: [] as { id: string; body: Record<string, unknown> }[],
    tests: [] as { body: Record<string, unknown> }[],
    refreshes: [] as string[],
    deletes: [] as string[],
    createError: null as ApiErrorFixture | null,
    settingsError: null as ApiErrorFixture | null,
    testError: null as ApiErrorFixture | null,
    testTools: [mcpTool('ping', 'Check server health.', true)] as MCPToolFixture[],
    refreshedTools: [
      mcpTool('search_meetings', 'Search meeting records.', true),
      mcpTool('ask_agent', 'Submit a question or follow-up.'),
      mcpTool('get_agent_response', 'Read the answer for a responseId.'),
    ] as MCPToolFixture[],
  };

  await page.route('**/k8s-access/api/v1/me', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(adminUser) }),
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
      body: JSON.stringify({
        enabled: true,
        configured: true,
        console_available: true,
        ai_enabled: true,
      }),
    }),
  );

  const errorResponse = (route: Parameters<Parameters<Page['route']>[1]>[0], error: ApiErrorFixture) =>
    route.fulfill({
      status: error.status,
      contentType: 'application/json',
      body: JSON.stringify({ error: error.message }),
    });

  await page.route('**/k8s-access/api/v1/admin/mcp-servers**', (route) => {
    const request = route.request();
    const method = request.method();
    const url = new URL(request.url());
    const rest = url.pathname.split('/api/v1/admin/mcp-servers')[1] ?? '';
    const segments = rest.split('/').filter(Boolean);
    const rawBody = request.postData();
    const body = rawBody ? (JSON.parse(rawBody) as Record<string, any>) : null;

    if (segments.length === 0) {
      if (method === 'POST') {
        state.creates.push({ body });
        if (state.createError) return errorResponse(route, state.createError);
        const created: MCPServerFixture = {
          id: 'm4',
          name: body!.name,
          description: body!.description ?? '',
          url: body!.url,
          enabled: body!.enabled ?? false,
          global: body!.global ?? false,
          auto_run: body!.auto_run ?? false,
          headers: (body!.headers ?? []).map((header: { name: string; value?: string }) => ({
            name: header.name,
            hint: `••••${(header.value ?? '').slice(-4)}`,
          })),
          tools: [mcpTool('ping', 'Check server health.', true)],
          overrides: [],
          created_at: '2026-12-19T11:00:00Z',
          updated_at: '2026-12-19T11:00:00Z',
        };
        state.servers.push(created);
        return route.fulfill({
          status: 201,
          contentType: 'application/json',
          body: JSON.stringify({ server: created }),
        });
      }
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ servers: state.servers }),
      });
    }

    if (segments.length === 1 && segments[0] === 'test' && method === 'POST') {
      state.tests.push({ body });
      if (state.testError) return errorResponse(route, state.testError);
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ tools: state.testTools }),
      });
    }

    const id = segments[0];
    const server = state.servers.find((item) => item.id === id);

    if (segments.length === 2 && segments[1] === 'settings' && method === 'PUT') {
      state.settingsPuts.push({ id, body });
      if (state.settingsError) return errorResponse(route, state.settingsError);
      if (server) {
        server.enabled = body!.enabled;
        server.global = body!.global;
        server.auto_run = body!.auto_run;
      }
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ server }),
      });
    }

    if (segments.length === 2 && segments[1] === 'refresh-tools' && method === 'POST') {
      state.refreshes.push(id);
      if (server) server.tools = state.refreshedTools;
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ server }),
      });
    }

    if (segments.length === 1) {
      if (method === 'PUT') {
        state.saves.push({ id, body });
        if (server) {
          const oldHeaders = [...server.headers];
          server.name = body!.name;
          server.description = body!.description ?? '';
          server.url = body!.url;
          server.headers = (body!.headers ?? []).map(
            (header: { name: string; value?: string }) => {
              const previous = oldHeaders.find(
                (item) => item.name.toLowerCase() === header.name.toLowerCase(),
              );
              if (!header.value) {
                return previous ?? { name: header.name, hint: '' };
              }
              return { name: header.name, hint: `••••${header.value.slice(-4)}` };
            },
          );
        }
        return route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({ server }),
        });
      }
      if (method === 'DELETE') {
        state.deletes.push(id);
        state.servers = state.servers.filter((item) => item.id !== id);
        return route.fulfill({ status: 204, body: '' });
      }
      if (!server) {
        return route.fulfill({
          status: 404,
          contentType: 'application/json',
          body: JSON.stringify({ error: 'MCP server not found' }),
        });
      }
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ server }),
      });
    }

    return route.fulfill({
      status: 404,
      contentType: 'application/json',
      body: JSON.stringify({ error: 'not found' }),
    });
  });

  return state;
}

test('lists MCP servers with tool counts, tool-call tags, global state and clusters', async ({
  page,
}) => {
  await asAdmin(page);
  await page.goto('/#/settings/mcp-servers');

  await expect(page.getByRole('heading', { name: 'MCP servers' })).toBeVisible();
  await expect(page.getByRole('menuitem', { name: 'MCP servers' })).toBeVisible();

  const supportRow = page.locator('tbody tr', { hasText: 'support' });
  await expect(supportRow.getByRole('button', { name: 'support' })).toBeVisible();
  await expect(supportRow).toContainText('Meeting troubleshooting');
  await expect(supportRow).toContainText('https://example.Bearerlab.co/mcp/teams/support');
  await expect(supportRow).toContainText('2 tools');
  await expect(supportRow).toContainText('Auto-run');
  await expect(supportRow).toContainText('prod — picked');
  await expect(page.getByRole('switch', { name: 'Enabled for support' })).toHaveAttribute(
    'aria-checked',
    'true',
  );
  await expect(page.getByRole('switch', { name: 'Global for support' })).toHaveAttribute(
    'aria-checked',
    'false',
  );

  const monitoringRow = page.locator('tbody tr', { hasText: 'monitoring' });
  await expect(monitoringRow).toContainText('5 tools');
  await expect(monitoringRow).toContainText('Asks first');
  await expect(monitoringRow).toContainText('all clusters');
  await expect(monitoringRow).toContainText('staging — off');
  await expect(page.getByRole('switch', { name: 'Global for monitoring' })).toHaveAttribute(
    'aria-checked',
    'true',
  );

  const docsRow = page.locator('tbody tr', { hasText: 'docs-search' });
  await expect(docsRow).toHaveClass(/mcp-row-off/);
  await expect(docsRow).toContainText('not picked on any cluster');
  await expect(page.getByRole('switch', { name: 'Enabled for docs-search' })).toHaveAttribute(
    'aria-checked',
    'false',
  );
});

test('inline Global and Enabled switches send the full settings body and update the row', async ({
  page,
}) => {
  const state = await asAdmin(page);
  await page.goto('/#/settings/mcp-servers');
  await expect(page.locator('tbody tr', { hasText: 'support' })).toBeVisible();

  const supportGlobal = page.getByRole('switch', { name: 'Global for support' });
  await supportGlobal.click();
  await expect.poll(() => state.settingsPuts.length).toBe(1);
  expect(state.settingsPuts[0]).toEqual({
    id: 'm1',
    body: { enabled: true, global: true, auto_run: true },
  });
  await expect(supportGlobal).toHaveAttribute('aria-checked', 'true');
  await expect(page.locator('tbody tr', { hasText: 'support' })).toContainText('all clusters');

  const docsRow = page.locator('tbody tr', { hasText: 'docs-search' });
  const docsEnabled = page.getByRole('switch', { name: 'Enabled for docs-search' });
  await docsEnabled.click();
  await expect.poll(() => state.settingsPuts.length).toBe(2);
  expect(state.settingsPuts[1]).toEqual({
    id: 'm3',
    body: { enabled: true, global: false, auto_run: false },
  });
  await expect(docsEnabled).toHaveAttribute('aria-checked', 'true');
  await expect(docsRow).not.toHaveClass(/mcp-row-off/);

  // A cap error reverts the optimistic switch and shows the server message.
  state.settingsError = {
    status: 400,
    message: 'prod would have 65 effective tools; the maximum is 64',
  };
  const monitoringGlobal = page.getByRole('switch', { name: 'Global for monitoring' });
  await monitoringGlobal.click();
  await expect(page.getByText(/prod would have 65 effective tools/)).toBeVisible();
  await expect(monitoringGlobal).toHaveAttribute('aria-checked', 'true');
  expect(state.settingsPuts[2]).toEqual({
    id: 'm2',
    body: { enabled: true, global: false, auto_run: false },
  });
});

test('row Test and Delete actions call the admin endpoints', async ({ page }) => {
  const state = await asAdmin(page);
  await page.goto('/#/settings/mcp-servers');
  const supportRow = page.locator('tbody tr', { hasText: 'support' });
  await expect(supportRow).toBeVisible();

  await supportRow.getByRole('button', { name: 'Test' }).click();
  await expect.poll(() => state.tests.length).toBe(1);
  expect(state.tests[0].body).toEqual({
    id: 'm1',
    url: 'https://example.Bearerlab.co/mcp/teams/support',
  });
  await expect(page.getByText('Connected · 1 tool discovered')).toBeVisible();

  state.testError = { status: 400, message: 'could not connect to the MCP server: timeout' };
  await supportRow.getByRole('button', { name: 'Test' }).click();
  await expect.poll(() => state.tests.length).toBe(2);
  await expect(page.getByText(/could not connect to the MCP server: timeout/)).toBeVisible();

  const docsRow = page.locator('tbody tr', { hasText: 'docs-search' });
  await docsRow.getByRole('button', { name: 'Delete' }).click();
  await page.locator('.ant-popconfirm').getByRole('button', { name: 'Delete' }).click();
  await expect.poll(() => state.deletes.length).toBe(1);
  expect(state.deletes).toEqual(['m3']);
  await expect(page.locator('tbody tr', { hasText: 'docs-search' })).toHaveCount(0);
});

test('add server modal validates inline, posts all fields and adds the row', async ({ page }) => {
  const state = await asAdmin(page);
  await page.goto('/#/settings/mcp-servers');
  await expect(page.getByRole('heading', { name: 'MCP servers' })).toBeVisible();

  await page.getByRole('button', { name: 'Add server' }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toBeVisible();

  // Required field validation stays inline and sends nothing.
  await dialog.getByRole('button', { name: 'Add server' }).click();
  await expect(dialog.getByText('Enter a server name.')).toBeVisible();
  expect(state.creates.length).toBe(0);

  await dialog.getByLabel('Name', { exact: true }).fill('kafka-lag');
  await dialog.getByLabel('Description', { exact: true }).fill('Diagnose consumer lag.');
  await dialog.getByLabel('Server URL', { exact: true }).fill('https://mcp.kafka.internal/mcp');
  await dialog.getByRole('button', { name: 'Add header' }).click();
  await dialog.getByLabel('Header name').fill('Authorization');
  await dialog.getByLabel('Header value').fill('Bearer tok');

  // A server-side validation error shows inline in the dialog.
  state.createError = {
    status: 400,
    message: 'could not connect to the MCP server: connection refused',
  };
  await dialog.getByRole('button', { name: 'Add server' }).click();
  await expect(
    dialog.getByText(/could not connect to the MCP server: connection refused/),
  ).toBeVisible();
  expect(state.creates.length).toBe(1);
  expect(state.creates[0].body).toEqual({
    name: 'kafka-lag',
    description: 'Diagnose consumer lag.',
    url: 'https://mcp.kafka.internal/mcp',
    headers: [{ name: 'Authorization', value: 'Bearer tok' }],
    enabled: true,
    global: false,
    auto_run: false,
  });

  state.createError = null;
  await dialog.getByRole('button', { name: 'Add server' }).click();
  await expect.poll(() => state.creates.length).toBe(2);
  expect(state.creates[1].body).toEqual({
    name: 'kafka-lag',
    description: 'Diagnose consumer lag.',
    url: 'https://mcp.kafka.internal/mcp',
    headers: [{ name: 'Authorization', value: 'Bearer tok' }],
    enabled: true,
    global: false,
    auto_run: false,
  });
  await expect(dialog).toBeHidden();
  await expect(page.getByRole('button', { name: 'kafka-lag' })).toBeVisible();
});

test('server settings tests the connection, saves headers and refreshes tools', async ({
  page,
}) => {
  const state = await asAdmin(page);
  await page.goto('/#/settings/mcp-servers/m1');

  await expect(page.getByRole('heading', { name: 'support' })).toBeVisible();
  await expect(page.locator('.mcp-title-tags')).toContainText('Enabled');
  await expect(page.locator('.mcp-title-tags')).toContainText('Auto-run');
  await expect(page.getByText('Bearer ••••••••••••4f9a')).toBeVisible();

  await page.getByRole('button', { name: 'Test connection' }).click();
  await expect.poll(() => state.tests.length).toBe(1);
  expect(state.tests[0].body).toEqual({
    id: 'm1',
    url: 'https://example.Bearerlab.co/mcp/teams/support',
    headers: [{ name: 'Authorization', value: '' }],
  });
  const result = page.locator('.mcp-test-result');
  await expect(result).toContainText('Connected · 1 tool discovered');
  await expect(result).toContainText('ping');
  await expect(result).toContainText('Check server health.');
  await expect(result).toContainText('read-only');

  // Unchanged stored headers are sent with an empty value so the server keeps them.
  await page.getByLabel('Description', { exact: true }).fill('Updated meeting assistant.');
  await page.getByRole('button', { name: 'Save changes' }).click();
  await expect.poll(() => state.saves.length).toBe(1);
  expect(state.saves[0]).toEqual({
    id: 'm1',
    body: {
      name: 'support',
      description: 'Updated meeting assistant.',
      url: 'https://example.Bearerlab.co/mcp/teams/support',
      headers: [{ name: 'Authorization', value: '' }],
    },
  });
  await expect(page.getByText('MCP server saved.')).toBeVisible();

  // Replace the stored value and add a new header row.
  await page.getByRole('button', { name: 'Replace' }).click();
  await page.getByLabel('New value for Authorization').fill('Bearer new-token');
  await page.getByRole('button', { name: 'Add header' }).click();
  await page.getByLabel('New header name').fill('X-Tenant');
  await page.getByLabel('New header value').fill('acme');
  await page.getByRole('button', { name: 'Save changes' }).click();
  await expect.poll(() => state.saves.length).toBe(2);
  expect(state.saves[1].body).toEqual({
    name: 'support',
    description: 'Updated meeting assistant.',
    url: 'https://example.Bearerlab.co/mcp/teams/support',
    headers: [
      { name: 'Authorization', value: 'Bearer new-token' },
      { name: 'X-Tenant', value: 'acme' },
    ],
  });

  // Refresh tools re-discovers the server's tools.
  await page.getByRole('button', { name: 'Refresh tools' }).click();
  await expect.poll(() => state.refreshes.length).toBe(1);
  expect(state.refreshes).toEqual(['m1']);
  await expect(page.getByText('search_meetings')).toBeVisible();
  await expect(page.getByText('Search meeting records.')).toBeVisible();
});

test('auto-run radio saves immediately with a warning and cap errors revert', async ({ page }) => {
  const state = await asAdmin(page);
  await page.goto('/#/settings/mcp-servers/m1');
  await expect(page.getByRole('heading', { name: 'support' })).toBeVisible();
  await expect(page.getByText(/Auto-run is on/)).toBeVisible();

  const askRadio = page.getByRole('radio', { name: /Ask before non-read-only tools/i });
  const autoRadio = page.getByRole('radio', { name: /Run all tools without asking/i });
  await expect(autoRadio).toBeChecked();

  await askRadio.click();
  await expect.poll(() => state.settingsPuts.length).toBe(1);
  expect(state.settingsPuts[0]).toEqual({
    id: 'm1',
    body: { enabled: true, global: false, auto_run: false },
  });
  await expect(askRadio).toBeChecked();
  await expect(page.getByText(/Auto-run is on/)).toHaveCount(0);

  await autoRadio.click();
  await expect.poll(() => state.settingsPuts.length).toBe(2);
  expect(state.settingsPuts[1]).toEqual({
    id: 'm1',
    body: { enabled: true, global: false, auto_run: true },
  });
  await expect(autoRadio).toBeChecked();
  await expect(page.getByText(/Auto-run is on/)).toBeVisible();

  state.settingsError = {
    status: 400,
    message: 'prod would have 65 effective tools; the maximum is 64',
  };
  const enabledSwitch = page.getByRole('switch', { name: 'Enabled for support' });
  await enabledSwitch.click();
  await expect(page.getByText(/prod would have 65 effective tools/)).toBeVisible();
  await expect(enabledSwitch).toHaveAttribute('aria-checked', 'true');
  expect(state.settingsPuts[2]).toEqual({
    id: 'm1',
    body: { enabled: false, global: false, auto_run: true },
  });
});
