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

const aiOn = {
  enabled: true,
  configured: true,
  console_available: true,
  ai_enabled: true,
};

const aiOff = {
  enabled: false,
  configured: true,
  console_available: true,
  ai_enabled: false,
};

const newConversation = {
  id: 'conv-new',
  cluster_id: 'c1',
  cluster_name: 'prod',
  title: '',
  last_activity_at: '2026-12-11T10:00:00Z',
};

const commandRun = {
  ID: 'run-new',
  Command: 'kubectl get pods',
  Classification: 'read_only',
  Mode: 'display',
  Initiator: 'user',
  Status: 'finished',
  ExitCode: 0,
  Output: 'pod-a 1/1 Running',
  OutputBytes: 19,
  OutputLines: 1,
  Sensitive: false,
  CreatedAt: '2026-12-11T10:00:01Z',
};

function sse(events: unknown[]): string {
  return events.map((event) => `data: ${JSON.stringify(event)}\n\n`).join('');
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => {
    resolve = done;
  });
  return { promise, resolve };
}

async function shell(page: Page, status = aiOn) {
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
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/*/predict**', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ prediction: '' }),
    }),
  );
}

/** An empty cluster: the list returns no rows; a create returns `newConversation`. */
async function emptyCluster(page: Page) {
  let createBody: unknown = null;
  let created = false;
  await page.route(/\/api\/v1\/me\/assistant\/conversations(\?.*)?$/, (route) => {
    if (route.request().method() === 'POST') {
      createBody = JSON.parse(route.request().postData() || '{}');
      created = true;
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ conversation: newConversation }),
      });
    }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ conversations: created ? [newConversation] : [] }),
    });
  });
  await page.route(/\/api\/v1\/me\/assistant\/conversations\/conv-new$/, (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ conversation: newConversation, messages: [], tool_runs: [] }),
    }),
  );
  return {
    get createBody() {
      return createBody;
    },
  };
}

test('an empty cluster shows a guided empty state', async ({ page }) => {
  await shell(page);
  const created = await emptyCluster(page);
  await page.goto('/#/console?cluster=c1');

  await expect(page.getByRole('heading', { name: 'No conversations in prod yet' })).toBeVisible();
  await expect(page.getByText(/Your first message starts a new conversation/i)).toBeVisible();
  await expect(page.getByText('kubectl get pods -A')).toBeVisible();
  await expect(page.getByText('Why is api-7f9 restarting?')).toBeVisible();

  await page.locator('.console-empty').getByRole('button', { name: 'Start a conversation' }).click();

  await expect.poll(() => created.createBody).toEqual({ cluster_id: 'c1', title: '' });
  await expect(page.getByRole('heading', { name: 'No conversations in prod yet' })).toBeHidden();
  // The new conversation is open before any message exists.
  await expect(
    page.locator('.console-convo-row.selected .console-convo-title'),
  ).toHaveText('Untitled');
});

test('the first question starts a conversation and sends into it', async ({ page }) => {
  await shell(page);
  const created = await emptyCluster(page);
  const stream = deferred<void>();
  const sent = page.waitForRequest(
    (request) =>
      request.method() === 'POST' &&
      request.url().includes('/api/v1/me/assistant/conversations/conv-new/messages'),
  );

  await page.route(/\/api\/v1\/me\/assistant\/conversations\/conv-new\/messages$/, async (route) => {
    await stream.promise;
    await route.fulfill({
      status: 200,
      contentType: 'text/event-stream',
      body: sse([
        { type: 'text_delta', text: 'The pod is OOMKilled.' },
        { type: 'run_finished' },
      ]),
    });
  });
  await page.route(/\/api\/v1\/me\/assistant\/conversations\/conv-new$/, (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        conversation: { ...newConversation, title: 'why is it crashing?' },
        messages: [
          {
            ID: 'm1',
            Role: 'user',
            Seq: 1,
            CreatedAt: '2026-12-11T10:00:00Z',
            Content: [{ type: 'text', text: 'why is it crashing?' }],
          },
          {
            ID: 'm2',
            Role: 'assistant',
            Seq: 2,
            CreatedAt: '2026-12-11T10:00:01Z',
            Content: [{ type: 'text', text: 'The pod is OOMKilled.' }],
          },
        ],
        tool_runs: [],
      }),
    }),
  );

  await page.goto('/#/console?cluster=c1');
  await page.getByRole('textbox', { name: /command or question/i }).fill('why is it crashing?');
  await page.getByRole('button', { name: 'Send' }).click();

  const request = await sent;
  expect(created.createBody).toEqual({ cluster_id: 'c1', title: '' });
  const body = JSON.parse(request.postData() || '{}');
  expect(body.content).toBe('why is it crashing?');
  // The browser also sends its IANA zone so log times can be phrased in the user's clock.
  expect(typeof body.timezone).toBe('string');
  expect(body.timezone.length).toBeGreaterThan(0);

  // The page opened the new conversation before the stream began: the empty state is
  // gone and the question is already in the transcript.
  await expect(page.getByRole('heading', { name: 'No conversations in prod yet' })).toBeHidden();
  await expect(
    page.locator('.console-msg.user').getByText('why is it crashing?'),
  ).toBeVisible();
  await expect(page.getByText('Start a conversation before asking a question.')).toBeHidden();

  stream.resolve();

  await expect(page.getByText('The pod is OOMKilled.')).toBeVisible();
  await expect(
    page.locator('.console-convo-row.selected .console-convo-title'),
  ).toHaveText('why is it crashing?');
});

test('the first command starts a conversation before the stream begins', async ({ page }) => {
  await shell(page);
  const created = await emptyCluster(page);
  const stream = deferred<void>();
  const sent = page.waitForRequest(
    (request) =>
      request.method() === 'POST' &&
      request.url().endsWith('/api/v1/me/assistant/console/messages'),
  );

  await page.route(/\/api\/v1\/me\/assistant\/console\/messages$/, async (route) => {
    await stream.promise;
    await route.fulfill({
      status: 200,
      contentType: 'text/event-stream',
      body: sse([
        {
          type: 'command_started',
          tool_run_id: 'run-new',
          command: 'kubectl get pods',
          classification: 'read_only',
          initiator: 'user',
        },
        { type: 'output_chunk', stream: 'stdout', data: 'pod-a 1/1 Running\n' },
        { type: 'command_finished', tool_run_id: 'run-new', exit_code: 0 },
        { type: 'run_finished' },
      ]),
    });
  });
  await page.route(/\/api\/v1\/me\/assistant\/conversations\/conv-new$/, (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        conversation: { ...newConversation, title: 'kubectl get pods' },
        messages: [
          {
            ID: 'm1',
            Role: 'user',
            Seq: 1,
            CreatedAt: '2026-12-11T10:00:00Z',
            Content: [{ type: 'text', text: 'kubectl get pods' }],
          },
        ],
        tool_runs: [commandRun],
      }),
    }),
  );

  await page.goto('/#/console?cluster=c1');
  await page.getByRole('textbox', { name: /command or question/i }).fill('kubectl get pods');
  await page.getByRole('button', { name: 'Run' }).click();

  const request = await sent;
  expect(created.createBody).toEqual({ cluster_id: 'c1', title: '' });
  expect(JSON.parse(request.postData() || '{}')).toEqual({
    cluster_id: 'c1',
    conversation_id: 'conv-new',
    content: 'kubectl get pods',
  });

  // The optimistic command is visible while the stream is still pending.
  await expect(page.getByRole('heading', { name: 'No conversations in prod yet' })).toBeHidden();
  await expect(page.locator('.console-msg').getByText('kubectl get pods').first()).toBeVisible();

  stream.resolve();

  await expect(page.locator('.cmd')).toBeVisible();
  await expect(
    page.locator('.console-convo-row.selected .console-convo-title'),
  ).toHaveText('kubectl get pods');
});

test('an AI-off empty cluster invites a command, not a question', async ({ page }) => {
  await shell(page, aiOff);
  await emptyCluster(page);
  await page.goto('/#/console?cluster=c1');

  await expect(page.getByRole('heading', { name: 'No conversations in prod yet' })).toBeVisible();
  await expect(
    page.getByText('Type a kubectl or helm command below. Your first command starts a new conversation.'),
  ).toBeVisible();
  await expect(page.getByText('Why is api-7f9 restarting?')).toHaveCount(0);
  await expect(page.getByText('kubectl get pods -A')).toBeVisible();
});

test('a failed conversation create keeps the text and sends nothing', async ({ page }) => {
  await shell(page);
  await page.route(/\/api\/v1\/me\/assistant\/conversations(\?.*)?$/, (route) => {
    if (route.request().method() === 'POST') {
      return route.fulfill({
        status: 500,
        contentType: 'application/json',
        body: JSON.stringify({ error: 'could not create a conversation' }),
      });
    }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ conversations: [] }),
    });
  });
  let messagePosted = false;
  await page.route(/\/messages$/, (route) => {
    messagePosted = true;
    return route.fulfill({ status: 500, body: 'should not be called' });
  });

  await page.goto('/#/console?cluster=c1');
  const box = page.getByRole('textbox', { name: /command or question/i });
  await box.fill('why is it crashing?');
  await page.getByRole('button', { name: 'Send' }).click();

  await expect(page.getByText('could not create a conversation')).toBeVisible();
  await expect(box).toHaveValue('why is it crashing?');
  expect(messagePosted).toBe(false);
});
