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

const clusters = { clusters: [{ id: 'c1', name: 'prod', description: 'Production' }] };
const conversation = {
  id: 'conv1',
  cluster_id: 'c1',
  cluster_name: 'prod',
  title: 'existing chat',
  status: 'active',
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
      body: JSON.stringify({ clusters: [], orphaned_clusters: [] }),
    }),
  );
  const all: Fixtures = {
    '/api/v1/me/assistant/status': { enabled: true, configured: true, console_available: true, ai_enabled: true },
    '/api/v1/me/assistant/clusters': clusters,
    '/api/v1/me/assistant/conversations': { conversations: [conversation] },
    '/api/v1/me/assistant/conversations/conv1': {
      conversation,
      messages: [],
      tool_runs: [],
    },
    ...fixtures,
  };
  for (const [path, body] of Object.entries(all)) {
    await page.route(`**/k8s-access${path}**`, (route) => {
      if (route.request().method() !== 'GET') {
        return route.fulfill({ status: 200, contentType: 'application/json', body: '{}' });
      }
      return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(body) });
    });
  }
}

test('the title-bar toggle hides the list and remembers it', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.getByRole('complementary', { name: /conversations/i })).toBeVisible();
  await page.getByRole('button', { name: /hide conversation list/i }).click();
  await expect(page.getByRole('complementary', { name: /conversations/i })).toHaveCount(0);

  await page.reload();
  await expect(page.getByRole('complementary', { name: /conversations/i })).toHaveCount(0);
  await expect(page.getByRole('button', { name: /show conversation list/i })).toBeVisible();
});

test('archives the open conversation from the menu', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const patch = page.waitForRequest(
    (request) => request.method() === 'PATCH' && request.url().includes('/conversations/conv1'),
  );
  await page.getByRole('button', { name: /conversation actions/i }).click();
  await page.getByRole('menuitem', { name: 'Archive' }).click();
  const body = JSON.parse((await patch).postData() || '{}');
  expect(body.status).toBe('archived');
});

test('renames the open conversation from the menu', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const patch = page.waitForRequest(
    (request) => request.method() === 'PATCH' && request.url().includes('/conversations/conv1'),
  );
  await page.getByRole('button', { name: /conversation actions/i }).click();
  await page.getByRole('menuitem', { name: 'Rename' }).click();
  await page.getByRole('textbox', { name: /conversation title/i }).fill('new title');
  await page.getByRole('button', { name: /^save$/i }).click();
  const body = JSON.parse((await patch).postData() || '{}');
  expect(body.title).toBe('new title');
});

test('deleting asks for confirmation first', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  let deleted = 0;
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1', (route) => {
    if (route.request().method() === 'DELETE') deleted += 1;
    return route.fulfill({ status: 200, contentType: 'application/json', body: '{}' });
  });
  await page.getByRole('button', { name: /conversation actions/i }).click();
  await page.getByRole('menuitem', { name: /delete conversation/i }).click();
  // A hard delete is irreversible, so it must never fire from one click.
  await expect(page.getByRole('dialog')).toBeVisible();
  await page.getByRole('button', { name: /cancel/i }).click();
  await expect(page.getByRole('dialog')).toHaveCount(0);
  expect(deleted).toBe(0);
  await expect(page).toHaveURL(/conversation=conv1/);
});

test('confirming the delete removes the conversation', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const request = page.waitForRequest(
    (req) => req.method() === 'DELETE' && req.url().includes('/conversations/conv1'),
  );
  await page.getByRole('button', { name: /conversation actions/i }).click();
  await page.getByRole('menuitem', { name: /delete conversation/i }).click();
  await page.getByRole('dialog').getByRole('button', { name: /^delete$/i }).click();
  await request;
});

test('there is exactly one new-conversation control', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.getByRole('button', { name: /new conversation/i })).toHaveCount(1);
});
