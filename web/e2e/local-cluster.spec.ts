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

const localCluster = {
  id: 'c-local',
  name: 'local',
  description: 'The cluster where this platform is installed',
  access_mode: 'local',
  disabled: false,
  validation_state: 'Ready',
  rbac_state: 'Applied',
  rbac_message: '',
  has_tunnel_prefix: false,
  has_tunnel_password: false,
  has_tunnel_ca: false,
  has_direct_ca: false,
};

const remoteCluster = {
  id: 'c-prod',
  name: 'alpha',
  description: 'Production',
  access_mode: 'direct',
  disabled: false,
  validation_state: 'Ready',
  rbac_state: 'Applied',
  rbac_message: '',
  direct_url: 'https://api.example.com',
  has_tunnel_prefix: false,
  has_tunnel_password: false,
  has_tunnel_ca: false,
  has_direct_ca: false,
};

async function asAdmin(page: Page) {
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
  // The server returns the local cluster first; the page keeps that order.
  await page.route('**/k8s-access/api/v1/admin/clusters', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ clusters: [localCluster, remoteCluster] }),
    }),
  );
  await page.route('**/k8s-access/api/v1/admin/policies', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ policies: [] }),
    }),
  );
}

test('the local cluster is listed first and hides the script and delete actions', async ({
  page,
}) => {
  await asAdmin(page);
  await page.goto('/#/admin/clusters');

  const rows = page.locator('.ant-table-tbody tr.ant-table-row');
  await expect(rows).toHaveCount(2);
  await expect(rows.nth(0)).toContainText('local');
  await expect(rows.nth(0)).toContainText('local');
  await expect(rows.nth(1)).toContainText('alpha');

  const localRow = rows.nth(0);
  await expect(localRow.getByRole('button', { name: 'Bootstrap' })).toHaveCount(0);
  await expect(localRow.getByRole('button', { name: 'Rotate' })).toHaveCount(0);
  await expect(localRow.getByRole('button', { name: 'Cleanup' })).toHaveCount(0);
  await expect(localRow.getByRole('button', { name: 'Delete' })).toHaveCount(0);
  // Settings that stay available for the local cluster.
  await expect(localRow.getByRole('button', { name: 'Configure logs' })).toBeVisible();
  await expect(localRow.getByRole('button', { name: 'Edit description' })).toBeVisible();
  await expect(localRow.getByRole('button', { name: 'Disable' })).toBeVisible();

  // A normal cluster keeps its bootstrap and delete actions.
  const remoteRow = rows.nth(1);
  await expect(remoteRow.getByRole('button', { name: 'Re-bootstrap' })).toBeVisible();
  await expect(remoteRow.getByRole('button', { name: 'Cleanup' })).toBeVisible();
  await expect(remoteRow.getByRole('button', { name: 'Delete' })).toBeVisible();
});
