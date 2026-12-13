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

test('a running command shows Running, a stop hint, and Stop just left of it', async ({ page }) => {
  await signedIn(page);
  let pending: Route | null = null;
  await page.route('**/k8s-access/api/v1/me/assistant/console/messages', (route) => {
    pending = route;
  });

  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const input = page.getByRole('textbox', { name: /command or question/i });
  await input.fill('kubectl get pods -w');
  await page.getByRole('button', { name: 'Run' }).click();

  // The primary button keeps its place but names the state, and the placeholder says what
  // is happening now instead of inviting a send the busy console would reject.
  const running = page.getByRole('button', { name: 'Running…' });
  await expect(running).toBeVisible();
  await expect(running).toBeDisabled();
  // The box empties on send, or the placeholder could never be seen.
  await expect(input).toHaveValue('');
  await expect(input).toHaveAttribute('placeholder', /command is running/i);
  const stop = page.getByRole('button', { name: /^stop$/i });
  await expect(stop).toBeVisible();

  // The command is the user's message: it must be in the conversation at once, not only
  // after the run ends and the transcript reloads.
  await expect(
    page.locator('.console-msg.user', { hasText: 'kubectl get pods -w' }),
  ).toBeVisible();

  // The two buttons form one right-aligned group: Stop sits immediately left of the
  // primary button, which still ends at the composer's right edge. Measure them in one
  // layout snapshot: separate boundingBox calls can straddle a relayout and report a
  // button pair that overlaps by a pixel.
  const { stop: stopBox, running: runningBox, input: inputBox } = await page.evaluate(() => {
    const rect = (element: Element | null) =>
      element?.getBoundingClientRect().toJSON() ?? null;
    const buttons = Array.from(document.querySelectorAll('button'));
    return {
      stop: rect(buttons.find((button) => button.textContent?.trim() === 'Stop') ?? null),
      running: rect(
        buttons.find((button) => button.textContent?.trim().startsWith('Running')) ?? null,
      ),
      input: rect(document.querySelector('textarea[aria-label="Command or question"]')),
    };
  });
  expect(stopBox && runningBox && inputBox).toBeTruthy();
  expect(stopBox!.x + stopBox!.width).toBeLessThanOrEqual(runningBox!.x);
  expect(runningBox!.x - (stopBox!.x + stopBox!.width)).toBeLessThanOrEqual(24);
  expect(Math.abs(inputBox!.x + inputBox!.width - (runningBox!.x + runningBox!.width)))
    .toBeLessThanOrEqual(16);

  await pending?.abort();
});

test('a question in flight shows Waiting and its own placeholder', async ({ page }) => {
  await signedIn(page);
  let pending: Route | null = null;
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1/messages', (route) => {
    pending = route;
  });

  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const input = page.getByRole('textbox', { name: /command or question/i });
  await input.fill('how many pods are running?');
  await page.getByRole('button', { name: 'Send' }).click();

  const waiting = page.getByRole('button', { name: 'Waiting…' });
  await expect(waiting).toBeVisible();
  await expect(waiting).toBeDisabled();
  await expect(input).toHaveValue('');
  await expect(input).toHaveAttribute('placeholder', /waiting for the assistant/i);
  await expect(page.getByRole('button', { name: /^stop$/i })).toBeVisible();

  await pending?.abort();
});

test('Stop is offered for a run left running by another tab', async ({ page }) => {
  // A display follow now outlives its viewer, so a reload can show a stored running row
  // with no local stream. Stop must remain reachable, and a stop must refresh the row.
  await signedIn(page);
  const running = {
    ID: 'run-x1',
    Command: 'kubectl -n my logs -f deploy/web',
    Classification: 'read_only',
    Mode: 'display',
    Initiator: 'user',
    Status: 'running',
    ExitCode: null,
    Output: 'partial output\n',
    OutputBytes: 15,
    OutputLines: 1,
    Sensitive: false,
  };
  const stopped = { ...running, Status: 'interrupted', ExitCode: -1 };
  let detailCalls = 0;
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1', (route) => {
    detailCalls += 1;
    const toolRuns = detailCalls === 1 ? [running] : [stopped];
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ conversation: conv1, messages: [], tool_runs: toolRuns }),
    });
  });
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1/stop', (route) =>
    route.fulfill({ status: 204, body: '' }),
  );

  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const stop = page.getByRole('button', { name: /^stop$/i });
  await expect(stop).toBeVisible();
  await stop.click();

  // The row becomes a stopped card after the refresh that follows the stop.
  await expect(page.locator('.badge.stopped')).toHaveText('stopped', { timeout: 10_000 });
  await expect(stop).toHaveCount(0);
});

test('a failed send puts the command back in the box', async ({ page }) => {
  // The box empties on send. If the request fails before anything ran, the user must not
  // lose what they typed.
  await signedIn(page);
  await page.route('**/k8s-access/api/v1/me/assistant/console/messages', (route) =>
    route.fulfill({
      status: 500,
      contentType: 'application/json',
      body: JSON.stringify({ error: 'executor unavailable' }),
    }),
  );

  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const input = page.getByRole('textbox', { name: /command or question/i });
  await input.fill('kubectl get pods');
  await page.getByRole('button', { name: 'Run' }).click();

  await expect(page.getByText(/executor unavailable/i)).toBeVisible();
  await expect(input).toHaveValue('kubectl get pods');
});

test('a dropped connection is reported in words and keeps the command', async ({ page }) => {
  // A fetch the network layer rejects reports only "Failed to fetch"; the user needs to
  // know the run was lost and to get their command back.
  await signedIn(page);
  await page.route('**/k8s-access/api/v1/me/assistant/console/messages', (route) =>
    route.abort('failed'),
  );

  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const input = page.getByRole('textbox', { name: /command or question/i });
  await input.fill('kubectl get pods');
  await page.getByRole('button', { name: 'Run' }).click();

  await expect(page.getByText(/connection lost before the command finished/i)).toBeVisible();
  await expect(input).toHaveValue('kubectl get pods');
});

test('Enter cannot start a second run while one is in flight', async ({ page }) => {
  await signedIn(page);
  let posts = 0;
  let pending: Route | null = null;
  await page.route('**/k8s-access/api/v1/me/assistant/console/messages', (route) => {
    posts += 1;
    pending = route;
  });

  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const input = page.getByRole('textbox', { name: /command or question/i });
  await input.fill('kubectl get pods -w');
  await input.press('Enter');
  await expect(page.getByRole('button', { name: 'Running…' })).toBeVisible();

  await input.press('Enter');
  await page.waitForTimeout(200);
  expect(posts).toBe(1);

  await pending?.abort();
});

test('no Stop button while nothing is in flight', async ({ page }) => {
  await signedIn(page);
  await page.route('**/k8s-access/api/v1/me/assistant/console/messages', (route) =>
    route.fulfill({ status: 200, contentType: 'text/event-stream', body: '' }),
  );
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.getByRole('button', { name: /^stop$/i })).toHaveCount(0);
});
