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

/** Holds the chat stream open so the test can push question events like the portal does. */
async function installStreamShim(page: Page) {
  await page.addInitScript(() => {
    const originalFetch = window.fetch.bind(window);
    type Active = {
      body: string;
      push: (chunk: string) => void;
      close: () => void;
    };
    let active: Active | null = null;
    (window as unknown as { __askStream: () => Active | null }).__askStream = () => active;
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
  await page.waitForFunction(() => Boolean((window as unknown as { __askStream?: () => unknown }).__askStream?.()));
}

async function pushEvent(page: Page, event: unknown) {
  await page.evaluate((payload) => {
    const win = window as unknown as { __askStream: () => { push: (chunk: string) => void } };
    win.__askStream().push(`data: ${payload}\n\n`);
  }, JSON.stringify(event));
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
        body: JSON.stringify({ conversation: conv1, messages: [], tool_runs: [] }),
      });
    }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ conversations: [conv1] }),
    });
  });
  await page.route(
    '**/k8s-access/api/v1/me/assistant/conversations/*/questions/*/answer',
    (route) => route.fulfill({ status: 204, body: '' }),
  );
}

async function openConsoleAndSend(page: Page, text = 'delete the old pod') {
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('textbox', { name: /command or question/i }).fill(text);
  await page.getByRole('button', { name: 'Send' }).click();
  await streamReady(page);
}

test('an ask_user question shows the card, a click answers, and the card clears', async ({
  page,
}) => {
  await signedIn(page);
  await openConsoleAndSend(page);

  await pushEvent(page, {
    type: 'question_required',
    conversation_id: 'conv1',
    tool_call_id: 'ask-1',
    question: 'Which pod should I delete?',
    options: ['web-0', 'web-1', 'web-2'],
  });

  const card = page.locator('.console-question');
  await expect(card).toBeVisible();
  await expect(page.getByRole('group', { name: /assistant question/i })).toBeVisible();
  await expect(card).toContainText('Which pod should I delete?');
  for (const option of ['web-0', 'web-1', 'web-2']) {
    await expect(card.getByRole('radio', { name: option })).toBeVisible();
  }
  await expect(card.getByRole('radio', { name: 'Other' })).toBeVisible();
  await expect(card.getByRole('textbox', { name: /other answer/i })).toBeVisible();
  await expect(card.getByRole('button', { name: 'Answer' })).toBeEnabled();

  // The transcript shows the pending question as an ask item.
  await expect(page.locator('.console-ask-line')).toContainText('Which pod should I delete?');

  const answer = page.waitForRequest(
    (request) =>
      request.method() === 'POST' && request.url().includes('/questions/ask-1/answer'),
  );
  await card.getByRole('radio', { name: 'web-1' }).check();
  await card.getByRole('button', { name: 'Answer' }).click();
  const request = await answer;
  expect(JSON.parse(request.postData() || '{}')).toEqual({ answer: 'web-1' });
  await expect(card).toHaveCount(0);

  await pushEvent(page, {
    type: 'question_answered',
    tool_call_id: 'ask-1',
    answer: 'web-1',
    status: 'answered',
  });
  await expect(page.locator('.console-ask-line')).toContainText('You answered: web-1');

  await pushEvent(page, { type: 'run_finished' });
});

test('the Other row types a free-text answer', async ({ page }) => {
  await signedIn(page);
  await openConsoleAndSend(page);

  await pushEvent(page, {
    type: 'question_required',
    conversation_id: 'conv1',
    tool_call_id: 'ask-2',
    question: 'Which pod should I delete?',
    options: ['web-0', 'web-1'],
  });

  const card = page.locator('.console-question');
  const other = card.getByRole('textbox', { name: /other answer/i });
  const answer = page.waitForRequest(
    (request) =>
      request.method() === 'POST' && request.url().includes('/questions/ask-2/answer'),
  );
  await other.fill('the one in namespace shop');
  await other.press('Enter');
  const request = await answer;
  expect(JSON.parse(request.postData() || '{}')).toEqual({ answer: 'the one in namespace shop' });
  await expect(card).toHaveCount(0);
});

test('a question with no options can still be answered from Other', async ({ page }) => {
  await signedIn(page);
  await openConsoleAndSend(page);
  await pushEvent(page, {
    type: 'question_required',
    conversation_id: 'conv1',
    tool_call_id: 'ask-3',
    question: 'Which namespace?',
  });
  const card = page.locator('.console-question');
  await expect(card.getByRole('radio')).toHaveCount(1);
  const answerButton = card.getByRole('button', { name: 'Answer' });
  await expect(answerButton).toBeDisabled();
  const other = card.getByRole('textbox', { name: /other answer/i });
  await other.fill('shop');
  await expect(answerButton).toBeEnabled();
  const answer = page.waitForRequest(
    (request) =>
      request.method() === 'POST' && request.url().includes('/questions/ask-3/answer'),
  );
  await answerButton.click();
  expect(JSON.parse((await answer).postData() || '{}')).toEqual({ answer: 'shop' });
});
