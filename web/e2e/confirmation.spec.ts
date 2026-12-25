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

const status = { enabled: true, configured: true, console_available: true, ai_enabled: true };
const clusters = { clusters: [{ id: 'c1', name: 'prod', description: 'Production' }] };
const conv1 = {
  id: 'conv1',
  cluster_id: 'c1',
  cluster_name: 'prod',
  title: 'existing chat',
  status: 'active',
  last_activity_at: '2026-12-04T10:00:00Z',
};

const confirmationEvent = {
  type: 'confirmation_required',
  tool_run_id: 'run1',
  conversation_id: 'conv1',
  command: 'kubectl delete pod web-0',
  kind: 'mutation',
  reason: 'unknown verb',
};

type Options = {
  conversations?: unknown[];
  event?: Record<string, unknown>;
};

async function signedIn(page: Page, options: Options = {}) {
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
  await page.route('**/k8s-access/api/v1/me/assistant/status', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(status) }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/clusters', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(clusters) }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/conversations**', (route) => {
    const request = route.request();
    if (request.method() === 'POST' && new URL(request.url()).pathname.endsWith('/conversations')) {
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ conversation: conv1 }),
      });
    }
    if (request.url().includes('/conversations/conv1') && request.method() === 'GET') {
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ conversation: conv1, messages: [], tool_runs: [] }),
      });
    }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ conversations: options.conversations ?? [conv1] }),
    });
  });
  const event = options.event ?? confirmationEvent;
  await page.route('**/k8s-access/api/v1/me/assistant/console/messages', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'text/event-stream',
      // A confirmation event, then the stream ends without a decision yet.
      body: `data: ${JSON.stringify(event)}\n\n`,
    }),
  );
}

async function startMutation(page: Page, command = 'kubectl delete pod web-0') {
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('textbox', { name: /command or question/i }).fill(command);
  await page.getByRole('button', { name: 'Run' }).click();
}

test('a mutation shows a confirmation card with the exact command', async ({ page }) => {
  await signedIn(page);
  await startMutation(page);
  const card = page.getByRole('alertdialog', { name: /confirm command/i });
  await expect(card).toBeVisible();
  await expect(card).toContainText('kubectl delete pod web-0');
  await expect(card.getByRole('button', { name: 'Approve' })).toBeVisible();
  await expect(card.getByRole('button', { name: 'Allow all similar' })).toBeVisible();
  await expect(card.getByRole('button', { name: 'Cancel' })).toBeVisible();
});

test('approve posts the decision for the run', async ({ page }) => {
  await signedIn(page);
  const decision = page.waitForRequest(
    (request) =>
      request.method() === 'POST' && request.url().includes('/tool-runs/run1/decision'),
  );
  await startMutation(page);
  await page.getByRole('alertdialog').getByRole('button', { name: 'Approve' }).click();
  const body = JSON.parse((await decision).postData() || '{}');
  expect(body.decision).toBe('approve');
});

test('allow all similar posts approve_similar for the run', async ({ page }) => {
  await signedIn(page);
  const decision = page.waitForRequest(
    (request) =>
      request.method() === 'POST' && request.url().includes('/tool-runs/run1/decision'),
  );
  await startMutation(page);
  await page
    .getByRole('alertdialog')
    .getByRole('button', { name: 'Allow all similar' })
    .click();
  const body = JSON.parse((await decision).postData() || '{}');
  expect(body.decision).toBe('approve_similar');
});

test('cancel posts the decision and returns the command to the composer', async ({ page }) => {
  await signedIn(page);
  const decision = page.waitForRequest(
    (request) =>
      request.method() === 'POST' && request.url().includes('/tool-runs/run1/decision'),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/*/tool-runs/*/decision', (route) =>
    route.fulfill({ status: 204, body: '' }),
  );
  await startMutation(page);
  const box = page.getByRole('textbox', { name: /command or question/i });
  // A finished run clears the composer; the cancel must put the command back for editing.
  await box.fill('');
  await page.getByRole('alertdialog').getByRole('button', { name: 'Cancel' }).click();
  const request = await decision;
  expect(JSON.parse(request.postData() || '{}').decision).toBe('deny');
  await expect(page.getByRole('alertdialog')).toHaveCount(0);
  await expect(box).toHaveValue('kubectl delete pod web-0');
});

test('a decision uses the conversation the event names', async ({ page }) => {
  // The command auto-created the conversation (D32), so the page has never seen this id.
  await signedIn(page, {
    conversations: [],
    event: { ...confirmationEvent, conversation_id: 'conv9' },
  });
  const decision = page.waitForRequest(
    (request) =>
      request.method() === 'POST' && request.url().includes('/conversations/conv9/tool-runs/run1/decision'),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/*/tool-runs/*/decision', (route) =>
    route.fulfill({ status: 204, body: '' }),
  );
  await page.goto('/#/console?cluster=c1');
  await page.getByRole('textbox', { name: /command or question/i }).fill('kubectl delete pod web-0');
  await page.getByRole('button', { name: 'Run' }).click();
  await page.getByRole('alertdialog').getByRole('button', { name: 'Cancel' }).click();
  expect((await decision).url()).toContain('/conversations/conv9/tool-runs/run1/decision');
});
