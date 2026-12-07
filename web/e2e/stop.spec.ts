import { expect, test, type Page, type Route } from '@playwright/test';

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

const status = { enabled: true, configured: true, console_available: true, ai_enabled: true };
const clusters = { clusters: [{ id: 'c1', name: 'prod', description: 'Production' }] };
const conv1 = {
  id: 'conv1',
  cluster_id: 'c1',
  cluster_name: 'prod',
  title: 'existing chat',
  last_activity_at: '2026-12-04T10:00:00Z',
};

async function signedIn(page: Page) {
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
  await page.route('**/k8s-access/api/v1/me/assistant/status', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(status) }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/clusters', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(clusters) }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/conversations**', (route) => {
    if (route.request().url().includes('/conversations/conv1') && route.request().method() === 'GET') {
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ conversation: conv1, messages: [], tool_runs: [] }),
      });
    }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ conversations: [conv1] }),
    });
  });
}

test('Stop appears while a send is in flight and stops the conversation run', async ({ page }) => {
  await signedIn(page);
  // Hold the console stream open so the send stays in flight, then release it at the end.
  let pending: Route | null = null;
  await page.route('**/k8s-access/api/v1/me/assistant/console/messages', (route) => {
    pending = route;
  });
  const stopped = page.waitForRequest(
    (request) =>
      request.method() === 'POST' && request.url().includes('/conversations/conv1/stop'),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1/stop', (route) =>
    route.fulfill({ status: 204, body: '' }),
  );

  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('textbox', { name: /command or question/i }).fill('kubectl get pods -w');
  await page.getByRole('button', { name: 'Run' }).click();

  const stop = page.getByRole('button', { name: /^stop$/i });
  await expect(stop).toBeVisible();
  await stop.click();
  expect((await stopped).url()).toContain('/conversations/conv1/stop');

  // The stream is still open; aborting it is what a stopped run does to the request.
  await pending?.abort();
  await expect(page.getByRole('button', { name: /^stop$/i })).toHaveCount(0);
});

test('no Stop button while nothing is in flight', async ({ page }) => {
  await signedIn(page);
  await page.route('**/k8s-access/api/v1/me/assistant/console/messages', (route) =>
    route.fulfill({ status: 200, contentType: 'text/event-stream', body: '' }),
  );
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.getByRole('button', { name: /^stop$/i })).toHaveCount(0);
});
