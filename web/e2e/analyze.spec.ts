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

const baseRun = {
  ID: 'run1',
  Command: 'kubectl get pods',
  Classification: 'read_only',
  Mode: 'display',
  Initiator: 'user',
  Status: 'finished',
  ExitCode: 1,
  Output: 'Error from server (NotFound): pods "api" not found',
  OutputBytes: 48,
  OutputLines: 1,
  Sensitive: false,
};

function detail(run: Record<string, unknown>) {
  return { conversation, messages: [], tool_runs: [run] };
}

type Options = {
  run?: Record<string, unknown>;
  aiEnabled?: boolean;
};

async function signedIn(page: Page, options: Options = {}) {
  const run = options.run ?? baseRun;
  const aiEnabled = options.aiEnabled ?? true;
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
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        enabled: aiEnabled,
        configured: true,
        console_available: true,
        ai_enabled: aiEnabled,
      }),
    }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/clusters', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(clusters) }),
  );
  // A trailing "**" is required: the list request carries "?cluster_id=c1", and a glob
  // that ends at "/conversations" does not match a query string. Without it the page's
  // Promise.all rejects and no card renders, which makes every "button is hidden"
  // assertion pass for the wrong reason.
  await page.route('**/k8s-access/api/v1/me/assistant/conversations**', (route) => {
    if (route.request().url().includes('/conversations/conv1')) {
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify(detail(run)),
      });
    }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ conversations: [conversation] }),
    });
  });
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1/tool-runs/*/analyze', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'text/event-stream',
      body: 'data: {"type":"run_finished"}\n\n',
    }),
  );
}

test('offers analysis on a typed command', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.getByRole('button', { name: /ask the ai about this/i })).toBeVisible();
});

test('calls the analyze endpoint with the run id', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const posted = page.waitForRequest(
    (request) => request.method() === 'POST' && request.url().includes('/tool-runs/run1/analyze'),
  );
  await page.getByRole('button', { name: /ask the ai about this/i }).click();
  expect((await posted).url()).toContain('/tool-runs/run1/analyze');
});

test('offers analysis on a successful command too', async ({ page }) => {
  // D40: the consent click matters, not the exit code.
  await signedIn(page, { run: { ...baseRun, ExitCode: 0 } });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.getByRole('button', { name: /ask the ai about this/i })).toBeVisible();
});

test('hides the action on a sensitive run', async ({ page }) => {
  await signedIn(page, { run: { ...baseRun, Sensitive: true } });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  // Prove the card rendered first: on an empty page every "is hidden" assertion passes.
  await expect(page.locator('.cmd')).toHaveCount(1);
  await expect(page.getByText(/may contain Secrets/i)).toBeVisible();
  await expect(page.getByRole('button', { name: /ask the ai about this/i })).toHaveCount(0);
});

test('hides the action when AI is off', async ({ page }) => {
  await signedIn(page, { aiEnabled: false });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.locator('.cmd')).toHaveCount(1);
  await expect(page.getByRole('button', { name: /ask the ai about this/i })).toHaveCount(0);
});

test('hides the action on a model-initiated run', async ({ page }) => {
  await signedIn(page, { run: { ...baseRun, Initiator: 'assistant' } });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.locator('.cmd')).toHaveCount(1);
  await expect(page.getByText('assistant', { exact: true }).first()).toBeVisible();
  await expect(page.getByRole('button', { name: /ask the ai about this/i })).toHaveCount(0);
});

test('hides the action while the command is still running', async ({ page }) => {
  await signedIn(page, { run: { ...baseRun, Status: 'running' } });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.locator('.cmd')).toHaveCount(1);
  // The card is present; the action must still be absent because the run is unfinished.
  await expect(page.getByRole('button', { name: /ask the ai about this/i })).toHaveCount(0);
});
