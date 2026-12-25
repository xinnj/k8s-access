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

const messages = [
  {
    ID: 'm1',
    Role: 'user',
    Content: [{ type: 'text', text: 'first question' }],
    Seq: 1,
    CreatedAt: '2026-12-04T10:00:00Z',
  },
  {
    ID: 'm2',
    Role: 'assistant',
    Content: [{ type: 'text', text: 'first answer' }],
    Seq: 2,
    CreatedAt: '2026-12-04T10:00:01Z',
  },
  {
    ID: 'm3',
    Role: 'user',
    Content: [{ type: 'text', text: 'second question' }],
    Seq: 3,
    CreatedAt: '2026-12-04T10:01:00Z',
  },
  {
    ID: 'm4',
    Role: 'assistant',
    Content: [{ type: 'text', text: 'second answer' }],
    Seq: 4,
    CreatedAt: '2026-12-04T10:01:01Z',
  },
];

/** Holds the chat stream open so the test can push events and finish it. */
async function installStreamShim(page: Page) {
  await page.addInitScript(() => {
    const originalFetch = window.fetch.bind(window);
    type Active = { push: (chunk: string) => void; close: () => void };
    let active: Active | null = null;
    (window as unknown as { __runStream: () => Active | null }).__runStream = () => active;
    window.fetch = (input: RequestInfo | URL, init?: RequestInit) => {
      const url =
        typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
      if (
        init?.method === 'POST' &&
        url.endsWith('/api/v1/me/assistant/conversations/conv1/messages')
      ) {
        const encoder = new TextEncoder();
        let controller!: ReadableStreamDefaultController<Uint8Array>;
        const stream = new ReadableStream<Uint8Array>({
          start(created) {
            controller = created;
          },
        });
        active = {
          push: (chunk) => controller.enqueue(encoder.encode(chunk)),
          close: () => controller.close(),
        };
        return Promise.resolve(
          new Response(stream, {
            status: 200,
            headers: { 'Content-Type': 'text/event-stream' },
          }),
        );
      }
      return originalFetch(input, init);
    };
  });
}

async function streamReady(page: Page) {
  await page.waitForFunction(() =>
    Boolean((window as unknown as { __runStream?: () => unknown }).__runStream?.()),
  );
}

async function pushEvent(page: Page, event: unknown) {
  await page.evaluate((payload) => {
    const win = window as unknown as { __runStream: () => { push: (chunk: string) => void } };
    win.__runStream().push(`data: ${payload}\n\n`);
  }, JSON.stringify(event));
}

async function closeStream(page: Page) {
  await page.evaluate(() => {
    (window as unknown as { __runStream: () => { close: () => void } }).__runStream().close();
  });
}

async function signedIn(page: Page) {
  await installStreamShim(page);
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
    const pathname = new URL(request.url()).pathname;
    if (request.method() === 'POST' && pathname.endsWith('/conversations')) {
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ conversation: conv1 }),
      });
    }
    if (request.method() === 'GET' && pathname.endsWith('/conversations/conv1')) {
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ conversation: conv1, active_run: false, messages, tool_runs: [] }),
      });
    }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ conversations: [conv1] }),
    });
  });
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1/stop', (route) =>
    route.fulfill({ status: 204, body: '' }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1/rewind', (route) =>
    route.fulfill({ status: 204, body: '' }),
  );
}

async function openConsoleAndSend(page: Page) {
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('textbox', { name: /command or question/i }).fill('do work');
  await page.getByRole('button', { name: 'Send' }).click();
  await streamReady(page);
}

test('the Stop button names Esc and stops the run', async ({ page }) => {
  await signedIn(page);
  await openConsoleAndSend(page);

  const stop = page.getByRole('button', { name: 'Stop' });
  await expect(stop).toBeVisible();
  await stop.hover();
  await expect(page.getByText('Stop (Esc)')).toBeVisible();

  const stopRequest = page.waitForRequest(
    (request) =>
      request.method() === 'POST' && request.url().endsWith('/conversations/conv1/stop'),
  );
  await stop.click();
  await stopRequest;

  await pushEvent(page, { type: 'run_finished', reason: 'stopped' });
  await closeStream(page);
  await expect(page.getByText('Stopped.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Stop' })).toHaveCount(0);
  await expect(page.getByRole('textbox', { name: /command or question/i })).toBeEnabled();
});

test('Escape stops the active run', async ({ page }) => {
  await signedIn(page);
  await openConsoleAndSend(page);

  const stopRequest = page.waitForRequest(
    (request) =>
      request.method() === 'POST' && request.url().endsWith('/conversations/conv1/stop'),
  );
  await page.keyboard.press('Escape');
  await stopRequest;
});

test('restoring an earlier run posts its message id and shows only the kept history', async ({
  page,
}) => {
  await signedIn(page);
  let kept = false;
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1', (route) => {
    if (route.request().method() !== 'GET') return route.continue();
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        conversation: conv1,
        active_run: false,
        messages: kept ? messages.slice(0, 2) : messages,
        tool_runs: [],
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1/rewind', (route) => {
    kept = true;
    return route.fulfill({ status: 204, body: '' });
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.getByText('second answer')).toBeVisible();

  const rewind = page.waitForRequest(
    (request) =>
      request.method() === 'POST' && request.url().endsWith('/conversations/conv1/rewind'),
  );
  await page.locator('.console-msg.user').first().hover();
  await page.getByRole('button', { name: 'Restore to here' }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toContainText('Commands already applied to the cluster are not undone.');
  await dialog.getByRole('button', { name: 'Restore' }).click();
  const request = await rewind;
  expect(JSON.parse(request.postData() || '{}')).toEqual({ run_message_id: 'm1' });
  await expect(page.getByText('second answer')).toHaveCount(0);
  await expect(page.getByText('first answer')).toBeVisible();
});
