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
const conv = {
  id: 'conv1',
  cluster_id: 'c1',
  cluster_name: 'prod',
  title: 'existing chat',
  status: 'active',
  last_activity_at: '2026-12-21T10:00:00Z',
};

type ActiveStream = {
  url: string;
  body: string;
  push: (chunk: string) => void;
  close: () => void;
};

/**
 * Playwright's route.fulfill sends the whole body at once, so live SSE streams are shimmed
 * at the fetch boundary to push events one at a time and observe the transcript between them.
 */
async function installStreamShim(page: Page) {
  await page.addInitScript(() => {
    const originalFetch = window.fetch.bind(window);
    let active: ActiveStream | null = null;
    (window as unknown as { __consoleStream: () => ActiveStream | null }).__consoleStream =
      () => active;
    window.fetch = (input: RequestInfo | URL, init?: RequestInit) => {
      const url =
        typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
      const path = new URL(url, window.location.origin).pathname;
      if (init?.method === 'POST' && /\/conversations\/[^/]+\/messages$/.test(path)) {
        const encoder = new TextEncoder();
        let controller!: ReadableStreamDefaultController<Uint8Array>;
        const stream = new ReadableStream<Uint8Array>({
          start(created) {
            controller = created;
          },
        });
        active = {
          url,
          body: typeof init.body === 'string' ? init.body : '',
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
    Boolean(
      (window as unknown as { __consoleStream?: () => unknown }).__consoleStream?.(),
    ),
  );
}

async function pushEvent(page: Page, event: unknown) {
  await page.evaluate((payload) => {
    (
      window as unknown as { __consoleStream: () => { push: (chunk: string) => void } }
    ).__consoleStream().push(`data: ${payload}\n\n`);
  }, JSON.stringify(event));
}

/** Signed in with the given conversation list and detail bodies per conversation id. */
async function signedIn(
  page: Page,
  options: {
    conversations?: unknown[];
    details?: Record<string, unknown>;
  } = {},
) {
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
  await page.route('**/k8s-access/api/v1/me/assistant/status**', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(status) }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/clusters**', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(clusters) }),
  );
  await page.route(/\/api\/v1\/me\/assistant\/conversations(\?.*)?$/, (route) => {
    if (route.request().method() === 'POST') {
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ conversation: { ...conv, id: 'conv-new', title: '' } }),
      });
    }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ conversations: options.conversations ?? [conv] }),
    });
  });
  await page.route(/\/api\/v1\/me\/assistant\/conversations\/[^/]+$/, (route) => {
    const id = new URL(route.request().url()).pathname.split('/').pop() ?? '';
    const detail = options.details?.[id] ?? {
      conversation: { ...conv, id },
      messages: [],
      tool_runs: [],
    };
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(detail),
    });
  });
}

/** The transcript scroll box's position. */
function scrollBox(page: Page) {
  return page.locator('.console-thread-scroll').evaluate((el) => ({
    scrollTop: el.scrollTop,
    scrollHeight: el.scrollHeight,
    clientHeight: el.clientHeight,
    distance: el.scrollHeight - el.clientHeight - el.scrollTop,
  }));
}

const longLogOutput = Array.from(
  { length: 200 },
  (_, i) => `2026-12-21T10:00:00Z ERROR dial tcp 10.0.0.7:${5432 + (i % 10)}: connect: connection refused`,
).join('\n');

async function streamLogSearch(page: Page, id: string) {
  await pushEvent(page, {
    type: 'log_search_started',
    tool_call_id: `call-${id}`,
    log_search_id: id,
    purpose: 'Find the checkout errors',
    summary: 'namespace=my pod=api-* last 15m | query: error',
  });
  await pushEvent(page, {
    type: 'log_search_finished',
    tool_call_id: `call-${id}`,
    log_search_id: id,
    status: 'finished',
    summary: 'namespace=my pod=api-* last 15m | query: error',
    total_hits: 4200,
    output: longLogOutput,
  });
}

test('a new AI conversation follows live output instead of staying at its top', async ({
  page,
}) => {
  // A log search card grows the transcript after the first question. The transcript must
  // follow it to the bottom, and the jump button must not appear: before this fix the
  // scroll position stayed at the top and the button never showed either.
  await page.setViewportSize({ width: 1280, height: 600 });
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('button', { name: /new conversation/i }).click();
  await page.getByRole('textbox', { name: /command or question/i }).fill('why is api failing?');
  await page.getByRole('button', { name: 'Send' }).click();
  await streamReady(page);

  await streamLogSearch(page, 'ls1');
  await expect(page.locator('.log-search')).toContainText('4,200 hits');

  const box = await scrollBox(page);
  expect(box.scrollHeight).toBeGreaterThan(box.clientHeight);
  expect(box.distance).toBeLessThanOrEqual(24);
  await expect(page.locator('.console-jump')).toHaveCount(0);

  // Scrolling up shows the jump button; clicking it returns to the bottom.
  await page.locator('.console-thread-scroll').evaluate((el) => {
    el.scrollTop = 0;
    el.dispatchEvent(new Event('scroll'));
  });
  await expect(page.locator('.console-jump')).toBeVisible();
  await page.locator('.console-jump').click();
  expect((await scrollBox(page)).distance).toBeLessThanOrEqual(24);
  await expect(page.locator('.console-jump')).toHaveCount(0);
});

test('a reader scrolled up sees the jump button when live output grows the transcript', async ({
  page,
}) => {
  // The reader scrolls up while the transcript already overflows; live output then grows
  // it further. No scroll event fires for the growth, yet the jump button must stay
  // offered and clicking it must reach the newest line.
  await page.setViewportSize({ width: 1280, height: 600 });
  const storedLines = Array.from({ length: 80 }, (_, i) => `- stored item ${i}`).join('\n');
  await signedIn(page, {
    details: {
      conv1: {
        conversation: conv,
        messages: [
          {
            ID: 'm1',
            Role: 'assistant',
            Seq: 1,
            CreatedAt: '2026-12-21T09:00:00Z',
            Content: [{ type: 'text', Text: storedLines }],
          },
        ],
        tool_runs: [],
      },
    },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.getByText('stored item 79')).toBeVisible();

  await page.locator('.console-thread-scroll').evaluate((el) => {
    el.scrollTop = 0;
    el.dispatchEvent(new Event('scroll'));
  });
  await expect(page.locator('.console-jump')).toBeVisible();

  await page.getByRole('textbox', { name: /command or question/i }).fill('why is api failing?');
  await page.getByRole('button', { name: 'Send' }).click();
  await streamReady(page);
  await streamLogSearch(page, 'ls1');
  await expect(page.locator('.log-search')).toContainText('4,200 hits');

  // Still offers the jump and it reaches the newest live card.
  await expect(page.locator('.console-jump')).toBeVisible();
  await page.locator('.console-jump').click();
  expect((await scrollBox(page)).distance).toBeLessThanOrEqual(24);
  await expect(page.locator('.console-jump')).toHaveCount(0);
});

test('starting a new conversation after scrolling up follows the new turn', async ({ page }) => {
  // Scrolling up in one conversation must not leave the next conversation detached from
  // its bottom, or carry the previous conversation's jump button with it.
  await page.setViewportSize({ width: 1280, height: 600 });
  const storedLines = Array.from({ length: 80 }, (_, i) => `- stored item ${i}`).join('\n');
  const old = { ...conv, id: 'conv-old', title: 'old chat' };
  await signedIn(page, {
    conversations: [old],
    details: {
      'conv-old': {
        conversation: old,
        messages: [
          {
            ID: 'm1',
            Role: 'assistant',
            Seq: 1,
            CreatedAt: '2026-12-21T09:00:00Z',
            Content: [{ type: 'text', Text: storedLines }],
          },
        ],
        tool_runs: [],
      },
    },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv-old');
  await expect(page.getByText('stored item 79')).toBeVisible();
  await page.locator('.console-thread-scroll').evaluate((el) => {
    el.scrollTop = 0;
    el.dispatchEvent(new Event('scroll'));
  });
  await expect(page.locator('.console-jump')).toBeVisible();

  await page.getByRole('button', { name: /new conversation/i }).click();
  await page.getByRole('textbox', { name: /command or question/i }).fill('why is api failing?');
  await page.getByRole('button', { name: 'Send' }).click();
  await streamReady(page);
  await streamLogSearch(page, 'ls1');
  await expect(page.locator('.log-search')).toContainText('4,200 hits');

  const box = await scrollBox(page);
  expect(box.scrollHeight).toBeGreaterThan(box.clientHeight);
  expect(box.distance).toBeLessThanOrEqual(24);
  await expect(page.locator('.console-jump')).toHaveCount(0);
});
