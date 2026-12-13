import { expect, test, type Page } from '@playwright/test';

const me = {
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

const status = { enabled: true, configured: true, console_available: true, ai_enabled: true };
const clusters = { clusters: [{ id: 'c1', name: 'prod', description: 'Production' }] };
const conversation = {
  id: 'conv1',
  cluster_id: 'c1',
  cluster_name: 'prod',
  title: 'existing chat',
  last_activity_at: '2026-12-04T10:00:00Z',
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
  const all: Fixtures = {
    '/api/v1/me/assistant/status': status,
    '/api/v1/me/assistant/clusters': clusters,
    '/api/v1/me/assistant/conversations': { conversations: [conversation] },
    '/api/v1/admin/assistant/settings': { configured: false, has_api_key: false },
    '/api/v1/admin/retention': {
      audit_days: 30,
      conversation_limit: 20,
      updated_at: '2026-12-08T00:00:00Z',
    },
    ...fixtures,
  };
  for (const [path, body] of Object.entries(all)) {
    await page.route(`**/k8s-access${path}**`, (route) =>
      route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(body) }),
    );
  }
}

test('Settings holds AI provider and Retention under Administration', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/access');
  await expect(page.getByText('Administration')).toBeVisible();
  await page.getByText('Settings', { exact: true }).click();
  await expect(page.getByRole('menuitem', { name: /AI provider/i })).toBeVisible();
  await expect(page.getByRole('menuitem', { name: /Retention/i })).toBeVisible();
});

test('the old AI provider route redirects into Settings', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/admin/assistant');
  await expect(page.getByRole('heading', { name: /AI provider/i })).toBeVisible();
  await expect.poll(() => new URL(page.url()).hash).toBe('#/settings/ai-provider');
});

test('the retention page loads the policy and saves it', async ({ page }) => {
  await signedIn(page);
  let putBody: unknown = null;
  await page.route('**/k8s-access/api/v1/admin/retention', async (route) => {
    if (route.request().method() === 'PUT') {
      putBody = JSON.parse(route.request().postData() || '{}');
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ audit_days: 7, conversation_limit: 5 }),
      });
    }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ audit_days: 30, conversation_limit: 20 }),
    });
  });

  await page.goto('/#/settings/retention');
  const audit = page.getByRole('spinbutton', { name: /audit events/i });
  const limit = page.getByRole('spinbutton', { name: /conversations per/i });
  await expect(audit).toHaveValue('30');
  await expect(limit).toHaveValue('20');

  await audit.fill('7');
  await limit.fill('5');
  await page.getByRole('button', { name: /^save$/i }).click();
  await expect.poll(() => putBody).toEqual({ audit_days: 7, conversation_limit: 5 });
  await expect(
    page.getByText('Retention saved. Changes apply within an hour.', { exact: true }),
  ).toBeVisible();
});

test('an empty retention value is rejected before saving', async ({ page }) => {
  await signedIn(page);
  let putCalled = false;
  await page.route('**/k8s-access/api/v1/admin/retention', (route) => {
    if (route.request().method() === 'PUT') {
      putCalled = true;
    }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ audit_days: 30, conversation_limit: 20 }),
    });
  });

  await page.goto('/#/settings/retention');
  await page.getByRole('spinbutton', { name: /audit events/i }).fill('');
  await page.getByRole('button', { name: /^save$/i }).click();
  await expect(page.getByText(/greater than or equal to 0/i)).toBeVisible();
  expect(putCalled).toBe(false);
});

test('the conversation menu no longer offers Archive', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const row = page.locator('.console-convo-row').first();
  await row.hover();
  await row.getByRole('button', { name: 'Conversation actions' }).click();
  await expect(page.getByRole('menuitem', { name: /rename/i })).toBeVisible();
  await expect(page.getByRole('menuitem', { name: /delete conversation/i })).toBeVisible();
  await expect(page.getByRole('menuitem', { name: /archive/i })).toHaveCount(0);
});
