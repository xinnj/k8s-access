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

const ready = {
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
};

const pending = {
  id: 'c2',
  name: 'dev',
  description: 'Development',
  access_mode: 'tunnel',
  validation_state: 'Pending',
  disabled: false,
  has_access: true,
  can_create: false,
  grants: [{ group: 'platform', profile: 'read', namespaces: ['*'] }],
  kubeconfigs: [],
};

const logsOnly = {
  id: 'c3',
  name: 'logs-only',
  description: 'Logs for the support team',
  access_mode: 'direct',
  validation_state: 'Ready',
  disabled: false,
  has_access: true,
  can_create: true,
  grants: [{ group: 'support', profile: 'log-search', namespaces: ['*'] }],
  kubeconfigs: [],
};

async function signedIn(page: Page) {
  await page.route('**/k8s-access/api/v1/me', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(me) }),
  );
  await page.route('**/k8s-access/api/v1/me/access', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ clusters: [ready, pending, logsOnly], orphaned_clusters: [] }),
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
        clusters: [
          { id: 'c1', name: 'prod', description: 'Production' },
          { id: 'c3', name: 'logs-only', description: 'Logs for the support team' },
        ],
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
}

test('a ready cluster opens the console by default and hides Manage in phase 1', async ({
  page,
}) => {
  await signedIn(page);
  await page.goto('/#/cluster/c1');

  await expect(page).toHaveURL(/#\/cluster\/c1\/console/);
  await expect(page.getByRole('tab', { name: 'Console' })).toBeVisible();
  await expect(page.getByRole('tab', { name: 'Manage' })).toHaveCount(0);
  await expect(page.getByRole('tab', { name: 'Access' })).toBeVisible();
});

test('a non-ready cluster opens Access and hides Console', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/cluster/c2');

  await expect(page).toHaveURL(/#\/cluster\/c2\/access/);
  await expect(page.getByRole('tab', { name: 'Access' })).toHaveAttribute(
    'aria-selected',
    'true',
  );
  await expect(page.getByRole('tab', { name: 'Console' })).toHaveCount(0);
});

test('a log-search-only grant hides Manage and Access and opens Console', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/cluster/c3/access');

  await expect(page).toHaveURL(/#\/cluster\/c3\/console/);
  await expect(page.getByRole('tab', { name: 'Console' })).toHaveAttribute(
    'aria-selected',
    'true',
  );
  await expect(page.getByRole('tab', { name: 'Manage' })).toHaveCount(0);
  await expect(page.getByRole('tab', { name: 'Access' })).toHaveCount(0);
});

test('an unknown cluster shows the unavailable panel', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/cluster/missing');

  await expect(page.getByText('Cluster unavailable')).toBeVisible();
});

test('a Ready cluster absent from the console list opens Access', async ({ page }) => {
  await signedIn(page);
  await page.route('**/k8s-access/api/v1/me/assistant/clusters', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ clusters: [] }),
    }),
  );

  await page.goto('/#/cluster/c1');
  await expect(page).toHaveURL(/#\/cluster\/c1\/access/);
  await expect(page.getByRole('tab', { name: 'Access' })).toHaveAttribute(
    'aria-selected',
    'true',
  );
  await expect(page.getByRole('tab', { name: 'Console' })).toHaveCount(0);
});
