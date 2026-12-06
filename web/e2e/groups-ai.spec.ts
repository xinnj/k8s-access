import { expect, test, type Page } from '@playwright/test';

const admin = {
  user: {
    id: 'u1',
    email: 'admin@example.com',
    display_name: 'Admin',
    enabled: true,
    is_admin: true,
    must_change_password: false,
    sso_linked: false,
  },
  groups: [],
  auth_method: 'local',
};

async function signedIn(page: Page) {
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
      body: JSON.stringify({
        enabled: true,
        configured: true,
        console_available: true,
        ai_enabled: true,
      }),
    }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/clusters', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: '{"clusters":[]}' }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/conversations', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: '{"conversations":[]}' }),
  );
  await page.route('**/k8s-access/api/v1/admin/users', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: '{"users":[]}' }),
  );
  await page.route('**/k8s-access/api/v1/admin/groups', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ groups: [{ id: 'g1', name: 'platform', ai_access: false }] }),
    }),
  );
  await page.route('**/k8s-access/api/v1/admin/groups/g1', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ id: 'g1', name: 'platform', ai_access: true }),
    }),
  );
}

test('the group switch sends the AI access change', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/admin/groups');
  const row = page.getByRole('row', { name: /platform/ });
  const toggle = row.getByRole('switch', { name: /ai access for platform/i });
  await expect(toggle).not.toBeChecked();

  const patch = page.waitForRequest(
    (request) => request.method() === 'PATCH' && request.url().includes('/api/v1/admin/groups/g1'),
  );
  await toggle.click();
  const body = JSON.parse((await patch).postData() || '{}');
  expect(body).toEqual({ ai_access: true });
  await expect(toggle).toBeChecked();
});
