import { expect, test, type Page } from '@playwright/test';

const member = {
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

const admin = {
  user: { ...member.user, is_admin: true },
  groups: ['platform'],
  auth_method: 'local',
};

function kubeconfig(id: string, label: string, cluster: { id: string; name: string }) {
  return {
    id,
    label,
    cluster_id: cluster.id,
    cluster_name: cluster.name,
    created_at: '2026-11-27T12:00:00Z',
    status: 'Active',
  };
}

const accessible = {
  id: 'c1',
  name: 'prod-eu',
  description: 'Production EU',
  access_mode: 'direct',
  validation_state: 'Ready',
  disabled: false,
  has_access: true,
  can_create: true,
  grants: [{ group: 'platform', profile: 'read', namespaces: ['*'] }],
  kubeconfigs: [],
};

const disabledCluster = {
  id: 'c2',
  name: 'disabled-cluster',
  access_mode: 'tunnel',
  validation_state: 'Ready',
  disabled: true,
  has_access: true,
  can_create: false,
  grants: [],
  kubeconfigs: [kubeconfig('kc-disabled', 'old-laptop', { id: 'c2', name: 'disabled-cluster' })],
};

const orphanCluster = {
  id: 'c3',
  name: 'orphan-cluster',
  access_mode: 'direct',
  validation_state: 'Ready',
  disabled: false,
  has_access: false,
  can_create: false,
  grants: [],
  kubeconfigs: [kubeconfig('kc-orphan', 'old-ci', { id: 'c3', name: 'orphan-cluster' })],
};

interface Options {
  me?: typeof member | typeof admin;
  clusters?: unknown[];
  orphaned?: unknown[];
  status?: Record<string, unknown>;
}

async function signedIn(page: Page, options: Options = {}) {
  await page.route('**/k8s-access/api/v1/me', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(options.me ?? member),
    }),
  );
  await page.route('**/k8s-access/api/v1/me/access', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        clusters: options.clusters ?? [accessible, disabledCluster],
        orphaned_clusters: options.orphaned ?? [orphanCluster],
      }),
    }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/status', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(
        options.status ?? {
          enabled: true,
          configured: true,
          console_available: true,
          ai_enabled: true,
        },
      ),
    }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/clusters', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ clusters: [] }),
    }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/conversations**', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ conversations: [] }),
    }),
  );
}

test('shows only disabled and orphaned kubeconfigs, with delete actions', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/access');

  await expect(page.getByRole('heading', { name: 'My kubeconfigs' })).toBeVisible();
  const cleanup = page.locator('.my-kubeconfigs');
  await expect(cleanup.getByText('prod-eu')).toHaveCount(0);
  await expect(cleanup.getByText('disabled-cluster')).toBeVisible();
  await expect(cleanup.getByText('orphan-cluster')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Create kubeconfig' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Download' })).toHaveCount(0);

  await page.getByRole('button', { name: 'Delete' }).first().click();
  await expect(page.getByText('Delete kubeconfig')).toBeVisible();

  await page.route('**/k8s-access/api/v1/me/kubeconfigs/**', (route) =>
    route.fulfill({ status: 204 }),
  );
  const deleted = page.waitForRequest(
    (request) =>
      request.method() === 'DELETE' &&
      request.url().includes('/api/v1/me/kubeconfigs/kc-disabled'),
  );
  await page.locator('.ant-popconfirm').getByRole('button', { name: 'Delete' }).click();
  await deleted;
});

test('an admin sees the AI provider link when the console is not configured', async ({ page }) => {
  await signedIn(page, {
    me: admin,
    clusters: [],
    orphaned: [],
    status: { enabled: true, configured: false, console_available: false, ai_enabled: false },
  });
  await page.goto('/#/access');

  await expect(page.getByText('The cluster console is not configured')).toBeVisible();
  const link = page.getByRole('link', { name: 'Configure the AI provider' });
  await expect(link).toBeVisible();
  await expect(link).toHaveAttribute('href', '#/settings/ai-provider');
});

test('shows the ask-an-administrator alert when the user has no clusters', async ({ page }) => {
  await signedIn(page, { clusters: [], orphaned: [] });
  await page.goto('/#/access');

  await expect(page.getByRole('heading', { name: 'My kubeconfigs' })).toBeVisible();
  await expect(page.getByText('No cluster access yet')).toBeVisible();
});

test('shows a nothing-to-clean alert when every cluster is active', async ({ page }) => {
  await signedIn(page, { clusters: [accessible], orphaned: [] });
  await page.goto('/#/access');

  await expect(page.getByText('Nothing to clean up')).toBeVisible();
  await expect(
    page.getByText(/manage active kubeconfigs from each cluster's Access tab/i),
  ).toBeVisible();
});

test('the cleanup page stops at a readable width', async ({ page }) => {
  await page.setViewportSize({ width: 1920, height: 1080 });
  await signedIn(page);
  await page.goto('/#/access');

  const width = await page
    .locator('.my-kubeconfigs-page')
    .evaluate((element) => element.getBoundingClientRect().width);
  expect(width).toBeLessThanOrEqual(1200);
  expect(width).toBeGreaterThan(900);
  const offsets = await page.locator('.my-kubeconfigs-page').evaluate((element) => {
    const parent = element.parentElement!.getBoundingClientRect();
    const own = element.getBoundingClientRect();
    return { left: own.left - parent.left, right: parent.right - own.right };
  });
  expect(Math.abs(offsets.left - offsets.right)).toBeLessThanOrEqual(2);
});

test('the avatar menu opens My kubeconfigs', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/cluster/c1/access');

  await page.getByRole('button', { name: 'Open profile' }).click();
  await page.getByRole('link', { name: 'My kubeconfigs' }).click();

  await expect(page).toHaveURL(/#\/access$/);
  await expect(page.getByRole('heading', { name: 'My kubeconfigs' })).toBeVisible();
});
