import { expect, test } from '@playwright/test';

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

const cluster = {
  id: 'c1',
  name: 'prod-eu',
  description: 'Production',
  access_mode: 'direct',
  validation_state: 'Ready',
  disabled: false,
  has_access: true,
  can_create: true,
  grants: [{ group: 'platform', profile: 'read', namespaces: ['*'] }],
  kubeconfigs: [] as Array<Record<string, unknown>>,
};

const kubeconfig = {
  id: 'kubeconfig-1',
  label: 'laptop',
  cluster_id: 'c1',
  cluster_name: 'prod-eu',
  created_at: '2026-12-04T10:00:00Z',
  status: 'Active',
};

test('the Access tab shows status chips and manages kubeconfigs', async ({ page }) => {
  let created = false;
  let deleted = false;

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
            ...cluster,
            kubeconfigs: created && !deleted ? [kubeconfig] : [],
          },
        ],
        orphaned_clusters: [],
      }),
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
  await page.route('**/k8s-access/api/v1/me/assistant/clusters', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        clusters: [{ id: 'c1', name: 'prod-eu', description: 'Production' }],
      }),
    }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/conversations**', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ conversations: [] }),
    }),
  );
  await page.route('**/k8s-access/api/v1/me/kubeconfigs', async (route) => {
    if (route.request().method() !== 'POST') {
      await route.fallback();
      return;
    }
    created = true;
    await route.fulfill({
      status: 201,
      contentType: 'application/json',
      body: JSON.stringify({
        kubeconfig,
        yaml: 'apiVersion: v1\nkind: Config\n',
        token: 'demo-token',
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/me/kubeconfigs/*/download', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        kubeconfig,
        yaml: 'apiVersion: v1\nkind: Config\n',
        token: 'demo-token',
      }),
    }),
  );
  await page.route('**/k8s-access/api/v1/me/kubeconfigs/*', async (route) => {
    if (route.request().method() !== 'DELETE') {
      await route.fallback();
      return;
    }
    deleted = true;
    await route.fulfill({ status: 204 });
  });

  await page.setViewportSize({ width: 1920, height: 1080 });
  await page.goto('/#/cluster/c1/access');

  const panelWidth = await page
    .locator('.access-panel')
    .evaluate((element) => element.getBoundingClientRect().width);
  expect(panelWidth).toBeLessThanOrEqual(1200);
  const offsets = await page.locator('.access-panel').evaluate((element) => {
    const parent = element.parentElement!.getBoundingClientRect();
    const own = element.getBoundingClientRect();
    return { left: own.left - parent.left, right: parent.right - own.right };
  });
  expect(Math.abs(offsets.left - offsets.right)).toBeLessThanOrEqual(2);

  const status = page.locator('.cluster-status');
  await expect(status.getByText('Cluster status')).toBeVisible();
  await expect(status.getByText('Connected')).toBeVisible();
  await expect(status.getByText('direct')).toBeVisible();
  await expect(status.getByText('TLS verified')).toBeVisible();

  await page.getByRole('button', { name: 'Create kubeconfig' }).click();
  const dialog = page.getByRole('dialog', { name: 'Create kubeconfig for prod-eu' });
  await dialog.getByLabel('Label (optional)').fill('laptop');
  const createRequest = page.waitForRequest(
    (request) =>
      request.url().includes('/k8s-access/api/v1/me/kubeconfigs') &&
      request.method() === 'POST',
  );
  await dialog.getByRole('button', { name: 'Create kubeconfig' }).click();

  expect((await createRequest).postDataJSON()).toMatchObject({
    cluster_id: 'c1',
    label: 'laptop',
  });

  const resultDialog = page.getByRole('dialog', { name: 'Kubeconfig: laptop' });
  await expect(resultDialog).toBeVisible();
  await resultDialog.getByRole('button', { name: 'Done' }).click();
  await expect(resultDialog).toBeHidden();
  await expect(page.getByRole('cell', { name: 'laptop' })).toBeVisible();

  const downloadRequest = page.waitForRequest(
    '**/k8s-access/api/v1/me/kubeconfigs/*/download',
  );
  await page.locator('.access-panel').getByRole('button', { name: 'Download' }).click();
  expect((await downloadRequest).url()).toContain(
    '/api/v1/me/kubeconfigs/kubeconfig-1/download',
  );
  await resultDialog.getByRole('button', { name: 'Done' }).click();

  await page.locator('.access-panel').getByRole('button', { name: 'Delete' }).click();
  const deleteRequest = page.waitForRequest(
    (request) =>
      request.url().includes('/k8s-access/api/v1/me/kubeconfigs/kubeconfig-1') &&
      request.method() === 'DELETE',
  );
  await page.locator('.ant-popconfirm').getByRole('button', { name: 'Delete' }).click();
  expect((await deleteRequest).url()).toContain('/api/v1/me/kubeconfigs/kubeconfig-1');
  await expect(page.getByRole('cell', { name: 'laptop' })).toHaveCount(0);
});
