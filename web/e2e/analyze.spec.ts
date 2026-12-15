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

function detail(
  run: Record<string, unknown>,
  messages: unknown[] = [],
  extraRuns: Array<Record<string, unknown>> = [],
) {
  return { conversation, messages, tool_runs: [run, ...extraRuns] };
}

type Options = {
  run?: Record<string, unknown>;
  aiEnabled?: boolean;
  conversations?: Array<typeof conversation>;
  messages?: unknown[];
  extraRuns?: Array<Record<string, unknown>>;
};

async function signedIn(page: Page, options: Options = {}) {
  const run = options.run ?? baseRun;
  const aiEnabled = options.aiEnabled ?? true;
  const conversations = options.conversations ?? [conversation];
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
        body: JSON.stringify(detail(run, options.messages ?? [], options.extraRuns ?? [])),
      });
    }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ conversations }),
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

test('attaches the run to the composer and sends nothing', async ({ page }) => {
  await signedIn(page);
  let posted = false;
  await page.route('**/analyze', (route) => {
    posted = true;
    return route.fulfill({ status: 500, body: 'must not send on attach' });
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('button', { name: /ask the ai about this/i }).click();
  await expect(page.getByText(/output of kubectl get pods attached/i)).toBeVisible();
  await page.waitForTimeout(300);
  expect(posted).toBe(false);
});

test('sends the typed question to the analyze endpoint', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('button', { name: /ask the ai about this/i }).click();
  const box = page.getByRole('textbox', { name: /command or question/i });
  await box.fill('why is it crashing?');
  const posted = page.waitForRequest(
    (request) => request.method() === 'POST' && request.url().includes('/tool-runs/run1/analyze'),
  );
  await page.getByRole('button', { name: 'Send' }).click();
  const body = JSON.parse((await posted).postData() || '{}');
  expect(body.question).toBe('why is it crashing?');
  await expect(page.getByText(/output of kubectl get pods attached/i)).toHaveCount(0);
});

test('a blank question is allowed and sends an empty string', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('button', { name: /ask the ai about this/i }).click();
  const posted = page.waitForRequest(
    (request) => request.method() === 'POST' && request.url().includes('/tool-runs/run1/analyze'),
  );
  await expect(page.getByRole('button', { name: 'Send' })).toBeEnabled();
  await page.getByRole('button', { name: 'Send' }).click();
  const body = JSON.parse((await posted).postData() || '{}');
  expect(body.question).toBe('');
});

test('a quote forces chat mode even for kubectl text', async ({ page }) => {
  await signedIn(page);
  let consoleCalled = false;
  await page.route('**/k8s-access/api/v1/me/assistant/console/messages', (route) => {
    consoleCalled = true;
    return route.fulfill({ status: 500, body: 'must not run as a command' });
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('button', { name: /ask the ai about this/i }).click();
  await page.getByRole('textbox', { name: /command or question/i }).fill('kubectl get pods');
  const posted = page.waitForRequest(
    (request) => request.method() === 'POST' && request.url().includes('/tool-runs/run1/analyze'),
  );
  await page.getByRole('button', { name: 'Send' }).click();
  expect((await posted).url()).toContain('/tool-runs/run1/analyze');
  expect(consoleCalled).toBe(false);
});

test('removing the quote restores command routing', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('button', { name: /ask the ai about this/i }).click();
  await page.getByRole('button', { name: /remove attached output/i }).click();
  await expect(page.getByText(/output of kubectl get pods attached/i)).toHaveCount(0);
  await page.getByRole('textbox', { name: /command or question/i }).fill('kubectl get pods');
  await expect(page.getByRole('button', { name: 'Run' })).toBeVisible();
});

test('a failed send keeps the quote and the text', async ({ page }) => {
  await signedIn(page);
  await page.unroute('**/k8s-access/api/v1/me/assistant/conversations/conv1/tool-runs/*/analyze');
  await page.route('**/analyze', (route) =>
    route.fulfill({
      status: 429,
      contentType: 'application/json',
      body: JSON.stringify({ error: 'too many assistant messages; try again in a minute' }),
    }),
  );
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('button', { name: /ask the ai about this/i }).click();
  const box = page.getByRole('textbox', { name: /command or question/i });
  await box.fill('why is it crashing?');
  await page.getByRole('button', { name: 'Send' }).click();
  await expect(page.getByText(/too many assistant messages/i)).toBeVisible();
  await expect(page.getByText(/output of kubectl get pods attached/i)).toBeVisible();
  await expect(box).toHaveValue('why is it crashing?');
});

test('shows and recalls the question, not the full prompt', async ({ page }) => {
  await signedIn(page, {
    messages: [
      {
        ID: 'm1', Role: 'user', Seq: 1, CreatedAt: '2026-12-04T10:00:00Z',
        Content: [{
          type: 'text',
          text: 'I ran this command in the cluster console and want your help with the output.\n\nMy question: why is it crashing?',
          display_text: 'why is it crashing?',
        }],
      },
      {
        ID: 'm2', Role: 'assistant', Seq: 2, CreatedAt: '2026-12-04T10:00:01Z',
        Content: [{ type: 'text', Text: 'Because it runs out of memory.' }],
      },
    ],
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.getByText('why is it crashing?')).toBeVisible();
  await expect(page.getByText(/I ran this command/)).toHaveCount(0);
  const box = page.getByRole('textbox', { name: /command or question/i });
  await box.focus();
  await box.press('ArrowUp');
  await expect(box).toHaveValue('why is it crashing?');
});

test('opening another conversation clears the attached output', async ({ page }) => {
  await signedIn(page, {
    conversations: [conversation, { ...conversation, id: 'conv2', title: 'second chat' }],
  });
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv2**', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ conversation: { ...conversation, id: 'conv2' }, messages: [], tool_runs: [] }),
    }),
  );
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('button', { name: /ask the ai about this/i }).click();
  await expect(page.getByText(/output of kubectl get pods attached/i)).toBeVisible();
  await page.getByText('second chat').click();
  await expect(page.getByText(/output of kubectl get pods attached/i)).toHaveCount(0);
});

test('a finished run does not clear a newer attachment or draft', async ({ page }) => {
  // A run can take minutes; its completion must not wipe what the user attached or typed
  // in the meantime.
  const secondRun = { ...baseRun, ID: 'run2', Command: 'kubectl get svc' };
  await signedIn(page, { extraRuns: [secondRun] });
  await page.route('**/analyze', async (route) => {
    await new Promise((resolve) => setTimeout(resolve, 1200));
    return route.fulfill({
      status: 200,
      contentType: 'text/event-stream',
      body: 'data: {"type":"run_finished"}\n\n',
    });
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const box = page.getByRole('textbox', { name: /command or question/i });
  const cardA = page.locator('div.cmd', { hasText: 'kubectl get pods' });
  await cardA.getByRole('button', { name: /ask the ai about this/i }).click();
  await box.fill('first question');
  await page.getByRole('button', { name: 'Send' }).click();

  const cardB = page.locator('div.cmd', { hasText: 'kubectl get svc' });
  await cardB.getByRole('button', { name: /ask the ai about this/i }).click();
  await box.fill('second question');

  await expect(page.getByRole('button', { name: 'Send' })).not.toHaveClass(
    /ant-btn-loading/,
    { timeout: 5000 },
  );
  await expect(page.getByText(/output of kubectl get svc attached/i)).toBeVisible();
  await expect(box).toHaveValue('second question');
});

test('does not accept a hidden prediction while a quote is attached', async ({ page }) => {
  await signedIn(page, {
    messages: [
      {
        ID: 'm1', Role: 'user', Seq: 1, CreatedAt: '2026-12-04T10:00:00Z',
        Content: [{ type: 'text', text: 'hi' }],
      },
      {
        ID: 'm2', Role: 'assistant', Seq: 2, CreatedAt: '2026-12-04T10:00:01Z',
        Content: [{ type: 'text', Text: 'hello' }],
      },
    ],
  });
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1/predict**', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ prediction: 'invisible suggestion' }),
    }),
  );
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('button', { name: /ask the ai about this/i }).click();
  const box = page.getByRole('textbox', { name: /command or question/i });
  await expect(box).toHaveAttribute('placeholder', /blank asks the default question/i);
  await box.press('ArrowRight');
  await expect(box).toHaveValue('');
});

test('a long command stays inside the quote chip', async ({ page }) => {
  await page.setViewportSize({ width: 600, height: 800 });
  // No spaces to wrap at: only ellipsis keeps this inside the chip.
  const longCommand = `kubectl get pods --field-selector=metadata.name=${'a'.repeat(400)}`;
  await signedIn(page, { run: { ...baseRun, Command: longCommand } });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('button', { name: /ask the ai about this/i }).click();
  const fits = await page
    .locator('.console-quote')
    .evaluate((element) => element.scrollWidth <= element.clientWidth + 1);
  expect(fits).toBe(true);
});

test('Enter sends a multi-line question with a quote attached', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('button', { name: /ask the ai about this/i }).click();
  const box = page.getByRole('textbox', { name: /command or question/i });
  await box.fill('first line');
  await box.press('Shift+Enter');
  await box.type('second line');
  await box.press('Alt+Enter');
  await box.type('third line');
  const posted = page.waitForRequest(
    (request) => request.method() === 'POST' && request.url().includes('/tool-runs/run1/analyze'),
  );
  await box.press('Enter');
  const body = JSON.parse((await posted).postData() || '{}');
  // Only these fields: the server rejects unknown keys.
  expect(body).toEqual({
    question: 'first line\nsecond line\nthird line',
    language: 'en',
  });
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
  await expect(page.locator('div.cmd')).toHaveCount(1);
  await expect(page.getByText(/may contain Secrets/i)).toBeVisible();
  await expect(page.getByRole('button', { name: /ask the ai about this/i })).toHaveCount(0);
});

test('hides the action when AI is off', async ({ page }) => {
  await signedIn(page, { aiEnabled: false });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.locator('div.cmd')).toHaveCount(1);
  await expect(page.getByRole('button', { name: /ask the ai about this/i })).toHaveCount(0);
});

test('hides the action on a model-initiated run', async ({ page }) => {
  await signedIn(page, { run: { ...baseRun, Initiator: 'assistant' } });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.locator('div.cmd')).toHaveCount(1);
  await expect(page.getByText('assistant', { exact: true }).first()).toBeVisible();
  await expect(page.getByRole('button', { name: /ask the ai about this/i })).toHaveCount(0);
});

test('hides the action while the command is still running', async ({ page }) => {
  await signedIn(page, { run: { ...baseRun, Status: 'running' } });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.locator('div.cmd')).toHaveCount(1);
  // The card is present; the action must still be absent because the run is unfinished.
  await expect(page.getByRole('button', { name: /ask the ai about this/i })).toHaveCount(0);
});
