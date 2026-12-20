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

const cluster = {
  id: 'c1',
  name: 'prod',
  description: 'Production',
  access_mode: 'direct',
  disabled: false,
  validation_state: 'Ready',
  rbac_state: 'Applied',
  rbac_message: '',
  has_tunnel_prefix: false,
  has_tunnel_password: false,
  has_tunnel_ca: false,
  has_direct_ca: false,
};

type ApiErrorFixture = { status: number; message: string };

const servers = [
  {
    id: 'id-billing',
    name: 'billing',
    description: 'Billing lookups.',
    enabled: true,
    global: false,
    auto_run: false,
    tool_count: 1,
    effective: false,
    overridden: false,
  },
  {
    id: 'id-support',
    name: 'support',
    description: 'Meeting troubleshooting and attendance lookup.',
    enabled: true,
    global: false,
    auto_run: true,
    tool_count: 2,
    effective: true,
    overridden: true,
  },
  {
    id: 'id-docs-search',
    name: 'docs-search',
    description: 'Search internal runbooks and design docs.',
    enabled: false,
    global: false,
    auto_run: false,
    tool_count: 3,
    effective: false,
    overridden: false,
  },
  {
    id: 'id-monitoring',
    name: 'monitoring',
    description: 'Grafana dashboards and Prometheus queries.',
    enabled: true,
    global: true,
    auto_run: false,
    tool_count: 5,
    effective: true,
    overridden: false,
  },
];

async function asAdmin(page: Page) {
  const state = {
    puts: [] as { method: string; pathname: string; body: unknown }[],
    saveError: null as ApiErrorFixture | null,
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
  await page.route('**/k8s-access/api/v1/admin/clusters', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ clusters: [cluster] }),
    }),
  );
  await page.route('**/k8s-access/api/v1/admin/policies', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ policies: [] }),
    }),
  );
  await page.route('**/k8s-access/api/v1/admin/clusters/c1/mcp-servers', (route) => {
    const request = route.request();
    if (request.method() === 'PUT') {
      state.puts.push({
        method: request.method(),
        pathname: new URL(request.url()).pathname,
        body: JSON.parse(request.postData() || '{}'),
      });
      if (state.saveError) {
        return route.fulfill({
          status: state.saveError.status,
          contentType: 'application/json',
          body: JSON.stringify({ error: state.saveError.message }),
        });
      }
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ servers }),
      });
    }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ servers }),
    });
  });
  return state;
}

test('configure MCP shows grouped global and cluster servers and saves the choices', async ({
  page,
}) => {
  const state = await asAdmin(page);
  await page.goto('/#/admin/clusters');
  await page.getByRole('button', { name: 'Configure MCP' }).click();

  const dialog = page.getByRole('dialog');
  await expect(dialog).toBeVisible();
  await expect(dialog.getByText('Configure MCP — prod')).toBeVisible();
  await expect(dialog.getByText('Global servers', { exact: true })).toBeVisible();
  await expect(dialog.getByText('on everywhere unless turned off here')).toBeVisible();
  await expect(dialog.getByText('Cluster servers', { exact: true })).toBeVisible();
  await expect(dialog.getByText('off by default; pick for prod')).toBeVisible();

  const monitoring = dialog.locator('.cluster-mcp-row', { hasText: 'monitoring' });
  await expect(monitoring.locator('.ant-tag', { hasText: /^Asks first$/ })).toBeVisible();
  await expect(monitoring).toContainText('Grafana dashboards and Prometheus queries.');
  await expect(monitoring).toContainText('5 tools');
  const monitoringSwitch = dialog.getByRole('switch', { name: 'monitoring' });
  await expect(monitoringSwitch).toBeChecked();

  const support = dialog.locator('.cluster-mcp-row', { hasText: 'support' });
  await expect(support.locator('.ant-tag', { hasText: /^Auto-run$/ })).toBeVisible();
  await expect(support).toContainText('Meeting troubleshooting and attendance lookup.');
  await expect(support).toContainText('2 tools');
  const supportCheckbox = dialog.getByRole('checkbox', { name: 'support' });
  await expect(supportCheckbox).toBeChecked();

  const billingCheckbox = dialog.getByRole('checkbox', { name: 'billing' });
  await expect(billingCheckbox).not.toBeChecked();

  const docsRow = dialog.locator('.cluster-mcp-row', { hasText: 'docs-search' });
  await expect(docsRow.locator('.ant-tag', { hasText: /^Disabled$/ })).toBeVisible();
  const docsCheckbox = dialog.getByRole('checkbox', { name: 'docs-search' });
  await expect(docsCheckbox).toBeDisabled();
  await expect(docsCheckbox).not.toBeChecked();

  await expect(dialog.getByText('2 on for prod · uses the mcp profile')).toBeVisible();

  await monitoringSwitch.click();
  await expect(dialog.getByText('1 on for prod · uses the mcp profile')).toBeVisible();
  await billingCheckbox.click();
  await expect(dialog.getByText('2 on for prod · uses the mcp profile')).toBeVisible();

  await dialog.getByRole('button', { name: 'Save' }).click();

  await expect.poll(() => state.puts.length).toBe(1);
  expect(state.puts[0].method).toBe('PUT');
  expect(state.puts[0].pathname).toBe('/k8s-access/api/v1/admin/clusters/c1/mcp-servers');
  expect(state.puts[0].body).toEqual({
    servers: [
      { id: 'id-billing', included: true },
      { id: 'id-support', included: true },
      { id: 'id-monitoring', included: false },
    ],
  });
  await expect(dialog).toBeHidden();
});

test('a cap error keeps the modal open and shows the server message', async ({ page }) => {
  const state = await asAdmin(page);
  state.saveError = {
    status: 400,
    message: 'prod would have 65 effective MCP tools; the maximum is 64',
  };
  await page.goto('/#/admin/clusters');
  await page.getByRole('button', { name: 'Configure MCP' }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toBeVisible();
  await dialog.getByRole('button', { name: 'Save' }).click();
  await expect(
    dialog.getByText(/prod would have 65 effective MCP tools; the maximum is 64/),
  ).toBeVisible();
  await expect(dialog).toBeVisible();
});
