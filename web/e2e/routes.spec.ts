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

const conversation = {
  id: 'conv1',
  cluster_id: 'c1',
  cluster_name: 'prod',
  title: 'Check the payment pods',
  status: 'active',
  last_activity_at: '2026-12-04T10:00:00Z',
};

const detail = {
  conversation,
  messages: [
    {
      ID: 'm1',
      Role: 'user',
      Seq: 1,
      CreatedAt: '2026-12-04T10:00:01Z',
      Content: [{ type: 'text', text: 'Why is payment-api restarting?' }],
    },
  ],
  tool_runs: [],
};

const accessCluster = {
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

async function signedIn(page: Page) {
  await page.route('**/k8s-access/api/v1/me', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(me) }),
  );
  await page.route('**/k8s-access/api/v1/me/access', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ clusters: [accessCluster], orphaned_clusters: [] }),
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
        clusters: [{ id: 'c1', name: 'prod', description: 'Production' }],
      }),
    }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/conversations**', (route) => {
    const url = route.request().url();
    const body = url.endsWith('/conv1') ? detail : { conversations: [conversation] };
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(body),
    });
  });
}

test('legacy console link keeps the conversation', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page).toHaveURL(/#\/cluster\/c1\/console\?conversation=conv1/);
  await expect(page.getByText('Check the payment pods')).toBeVisible();
});

test('bare console goes to the first cluster console', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console');
  await expect(page).toHaveURL(/#\/cluster\/c1\/console(\?|$)/);
});

test('conversation query survives tab switches', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/cluster/c1/console?conversation=conv1');
  await expect(page.getByText('Check the payment pods')).toBeVisible();
  await expect(page.getByText('Why is payment-api restarting?')).toBeVisible();

  await page.getByRole('tab', { name: 'Access' }).click();
  await expect(page).toHaveURL(/conversation=conv1/);

  await page.getByRole('tab', { name: 'Console' }).click();
  await expect(page.getByText('Check the payment pods')).toBeVisible();
  await expect(page.getByText('Why is payment-api restarting?')).toBeVisible();
});

test('the home route opens the first accessible cluster', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/');
  await expect(page).toHaveURL(/#\/cluster\/c1\/console(\?|$)/);
});

test('an unavailable tab redirects with a notice and without a history entry', async ({ page }) => {
  await signedIn(page);
  // No conversations: an auto-open would add its own history entry and hide the redirect.
  await page.route('**/k8s-access/api/v1/me/assistant/conversations**', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ conversations: [] }),
    }),
  );
  await page.goto('/#/cluster/c1/access');
  await expect(page.getByRole('tab', { name: 'Access' })).toHaveAttribute(
    'aria-selected',
    'true',
  );

  await page.evaluate(() => {
    window.location.hash = '#/cluster/c1/manage';
  });
  await expect(page).toHaveURL(/#\/cluster\/c1\/console/);
  await expect(page.getByText('Manage is not available; opened Console instead.')).toBeVisible();

  // The redirect replaced the unavailable entry, so Back reaches the previous page instead
  // of bouncing between the requested tab and its fallback.
  await page.goBack();
  await expect(page).toHaveURL(/#\/cluster\/c1\/access/);
});

test('a conversation-count failure does not hide the clusters', async ({ page }) => {
  await signedIn(page);
  await page.route('**/k8s-access/api/v1/me/assistant/conversations**', (route) =>
    route.fulfill({ status: 500, contentType: 'application/json', body: '{}' }),
  );

  await page.goto('/#/');
  await expect(page).toHaveURL(/#\/cluster\/c1\/console/);
  await expect(page.getByRole('menuitem', { name: /prod/ })).toBeVisible();
});
