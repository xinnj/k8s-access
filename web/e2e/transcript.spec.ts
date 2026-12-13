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
  created_at: '2026-12-04T10:00:00Z',
  last_activity_at: '2026-12-04T10:00:00Z',
};

// The portal serializes store.ToolRun directly, so keys are Go field names.
const toolRun = {
  ID: 'run1',
  Command: 'kubectl get pods',
  Classification: 'read_only',
  Mode: 'display',
  Initiator: 'assistant',
  Status: 'finished',
  ExitCode: 0,
  Output: 'NAME READY\napi 1/1',
  OutputBytes: 20,
  OutputLines: 2,
  Sensitive: false,
};

const sensitiveRun = { ...toolRun, ID: 'run2', Command: 'kubectl get secret db', Sensitive: true };

const detail = {
  conversation,
  messages: [
    { ID: 'm1', Role: 'user', Seq: 1, CreatedAt: '2026-12-04T10:00:00Z', Content: [{ type: 'text', Text: 'show pods' }] },
    { ID: 'm2', Role: 'assistant', Seq: 2, CreatedAt: '2026-12-04T10:00:01Z', Content: [{ type: 'text', Text: 'Here they are.' }] },
  ],
  tool_runs: [toolRun],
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
  const all: Fixtures = {
    '/api/v1/me/assistant/status': { enabled: true, configured: true, console_available: true, ai_enabled: true },
    '/api/v1/me/assistant/clusters': clusters,
    // Longest path first: Playwright routes are last-registered-wins, and the list path
    // is a prefix of the detail path, so the detail must be registered after the list.
    '/api/v1/me/assistant/conversations': { conversations: [conversation] },
    '/api/v1/me/assistant/conversations/conv1': detail,
    ...fixtures,
  };
  for (const [path, body] of Object.entries(all)) {
    await page.route(`**/k8s-access${path}**`, (route) =>
      route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(body) }),
    );
  }
}

test('renders the stored transcript and a command card', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.getByText('show pods')).toBeVisible();
  await expect(page.getByText('Here they are.')).toBeVisible();
  await expect(page.getByText('kubectl get pods')).toBeVisible();
  await expect(page.getByText('NAME READY', { exact: false })).toBeVisible();
  await expect(page.getByText('read-only')).toBeVisible();
  await expect(page.getByText('assistant').first()).toBeVisible();
});

test('copies the command output, not the command', async ({ page, context }) => {
  await context.grantPermissions(['clipboard-read', 'clipboard-write']);
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('button', { name: 'Copy output' }).click();
  await expect(page.getByText('Copied.')).toBeVisible();
  const copied = await page.evaluate(() => navigator.clipboard.readText());
  expect(copied).toBe('NAME READY\napi 1/1');
  expect(copied).not.toContain('kubectl get pods');
});

test('a sensitive run has no copy output action', async ({ page }) => {
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': { ...detail, tool_runs: [sensitiveRun] },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.getByRole('button', { name: 'Copy output' })).toHaveCount(0);
});

test('a run with no output has no copy output action', async ({ page }) => {
  const empty = { ...toolRun, ID: 'run4', Output: '', OutputBytes: 0, OutputLines: 0 };
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': { ...detail, tool_runs: [empty] },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.getByRole('button', { name: 'Copy output' })).toHaveCount(0);
});

test('marks sensitive output as not sent to AI', async ({ page }) => {
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': { ...detail, tool_runs: [sensitiveRun] },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.getByText(/not sent to AI/i).first()).toBeVisible();
  // The output must not be rendered at all for a sensitive run.
  await expect(page.locator('.cmd-out.withheld')).toBeVisible();
});

test('a canceled run adds no card to the transcript', async ({ page }) => {
  // Deny leaves the run stored with status "denied", but nothing ran: a card would read
  // as if the command executed. The transcript still renders its messages.
  const denied = {
    ...toolRun,
    ID: 'run3',
    Command: 'kubectl frobnicate pods',
    Classification: 'mutation',
    Initiator: 'user',
    Status: 'denied',
    ExitCode: null,
    Output: '',
    OutputBytes: 0,
    OutputLines: 0,
  };
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': { ...detail, tool_runs: [denied] },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.getByText('Here they are.')).toBeVisible();
  await expect(page.locator('div.cmd')).toHaveCount(0);
  await expect(page.getByText('Canceled before it ran.')).toHaveCount(0);
});

test('a conversation opened by URL loads even when the list is stale', async ({ page }) => {
  // The conversation list was fetched before this conversation existed (a fresh one
  // opened from the URL). The transcript must still load and search must work.
  await signedIn(page, {
    '/api/v1/me/assistant/conversations': { conversations: [] },
  });
  await page.goto('/#/console?cluster=c1');
  await expect(page.getByRole('textbox', { name: /command or question/i })).toBeVisible();
  await page.evaluate(() => {
    location.hash = '#/console?cluster=c1&conversation=conv1';
  });
  await expect(page.getByText('Here they are.')).toBeVisible();
  await page.getByRole('button', { name: 'Search in conversation' }).click();
  await expect(page.getByRole('textbox', { name: 'Search this conversation' })).toBeFocused();
});

test('a missing conversation falls back to the newest without an error', async ({ page }) => {
  // Retention prunes conversations, and a tab can outlive the one in its URL. The console
  // must recover silently: open the newest conversation and rewrite the URL.
  await signedIn(page);
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/gone', (route) =>
    route.fulfill({
      status: 404,
      contentType: 'application/json',
      body: JSON.stringify({ error: 'conversation not found' }),
    }),
  );
  await page.goto('/#/console?cluster=c1&conversation=gone');
  await expect(
    page.locator('.console-convo-row.selected .console-convo-title'),
  ).toHaveText('existing chat');
  await expect(page.getByText('conversation not found')).toHaveCount(0);
  await expect(page).toHaveURL(/conversation=conv1/);
});

test('the conversation list shows the retention limit and the count', async ({ page }) => {
  const second = { ...conversation, id: 'conv2', title: 'another chat' };
  await signedIn(page, {
    '/api/v1/me/assistant/status': {
      enabled: true,
      configured: true,
      console_available: true,
      ai_enabled: true,
      conversation_limit: 20,
    },
    '/api/v1/me/assistant/conversations': { conversations: [conversation, second] },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.locator('.console-count')).toHaveText('2 / 20');
  await expect(page.getByText(/next new conversation deletes/i)).toHaveCount(0);
});

test('at the cap the list warns that the oldest will be deleted', async ({ page }) => {
  const second = { ...conversation, id: 'conv2', title: 'another chat' };
  await signedIn(page, {
    '/api/v1/me/assistant/status': {
      enabled: true,
      configured: true,
      console_available: true,
      ai_enabled: true,
      conversation_limit: 2,
    },
    '/api/v1/me/assistant/conversations': { conversations: [conversation, second] },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.locator('.console-count')).toHaveText('2 / 2');
  await expect(page.locator('.console-count')).toHaveClass(/full/);
  await expect(page.getByText('The next new conversation deletes the oldest one.')).toBeVisible();
});

test('an unlimited retention shows just the count', async ({ page }) => {
  await signedIn(page, {
    '/api/v1/me/assistant/status': {
      enabled: true,
      configured: true,
      console_available: true,
      ai_enabled: true,
      conversation_limit: 0,
    },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.locator('.console-count')).toHaveText('1');
  await expect(page.getByText(/next new conversation deletes/i)).toHaveCount(0);
});

test('a tool-only assistant turn leaves no empty bubble', async ({ page }) => {
  // A model turn that only calls a tool has no text. It must not render an "Assistant"
  // bubble with nothing in it — the command card already represents that turn.
  const toolOnly = {
    ID: 'm3',
    Role: 'assistant',
    Seq: 3,
    CreatedAt: '2026-12-04T10:00:02Z',
    Content: [
      { type: 'tool_use', ID: 'tu1', Name: 'run_command', Input: { command: 'kubectl get pods' } },
    ],
  };
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': {
      ...detail,
      messages: [...detail.messages, toolOnly],
    },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  // One real assistant message (m2); the tool-only turn adds no bubble.
  await expect(page.locator('.console-who', { hasText: 'Assistant' })).toHaveCount(1);
});

test('command cards stay beside the turn that produced them', async ({ page }) => {
  // The reported bug: after the user asked a follow-up question, the first command card
  // moved below the new messages (all messages rendered before all cards), so it looked
  // as if its output had disappeared and the follow-up's output had doubled.
  const messages = [
    {
      ID: 'm1', Role: 'user', Seq: 1, CreatedAt: '2026-12-04T10:00:01Z',
      Content: [{ type: 'text', text: 'kubectl get pod -n my' }],
    },
    {
      ID: 'm2', Role: 'user', Seq: 2, CreatedAt: '2026-12-04T10:00:03Z',
      Content: [{ type: 'text', text: 'show all pods of my ns' }],
    },
    {
      ID: 'm3', Role: 'assistant', Seq: 3, CreatedAt: '2026-12-04T10:00:04Z',
      Content: [{ Text: '', Type: 'tool_call', ToolCallID: 'call_1' }],
    },
    {
      ID: 'm4', Role: 'user', Seq: 4, CreatedAt: '2026-12-04T10:00:05Z',
      Content: [{ Text: '[output withheld: contains Secret data or was display-only]', Type: 'tool_result', ToolCallID: 'call_1' }],
    },
    {
      ID: 'm5', Role: 'assistant', Seq: 5, CreatedAt: '2026-12-04T10:00:06Z',
      Content: [{ Text: 'The pod list is displayed above.', Type: 'text' }],
    },
  ];
  const runs = [
    { ...toolRun, ID: 'run-you', Initiator: 'user', CreatedAt: '2026-12-04T10:00:02Z' },
    { ...toolRun, ID: 'run-assistant', Initiator: 'assistant', CreatedAt: '2026-12-04T10:00:04.500Z' },
  ];
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': {
      conversation,
      messages,
      tool_runs: runs,
    },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  // Wait for both turns and both cards; the fetches are async.
  await expect(page.locator('div.cmd')).toHaveCount(2);
  await expect(page.getByText('The pod list is displayed above.')).toBeVisible();

  const order = await page.locator('.console-thread > *').evaluateAll((elements) =>
    elements.map((element) => {
      if (element.classList.contains('cmd')) {
        return `cmd:${element.querySelector('.badge.init')?.textContent ?? ''}`;
      }
      const who = element.querySelector('.console-who')?.textContent ?? '';
      const text = element.querySelector('p, .md-para')?.textContent ?? '';
      return `msg:${who} ${text.slice(0, 40)}`;
    }),
  );
  expect(order).toEqual([
    'msg:You kubectl get pod -n my',
    'cmd:you',
    'msg:You show all pods of my ns',
    'cmd:assistant',
    'msg:Assistant The pod list is displayed above.',
  ]);
  // A tool result is conversation plumbing, not something the user said.
  await expect(page.getByText(/output withheld/)).toHaveCount(0);
});

test('the hidden narration does not disturb the card', async ({ page }) => {
  // The model's narration is stored with its tool call, but the console shows the step
  // sentence instead. The card and the final answer keep their places.
  const messages = [
    {
      ID: 'm1', Role: 'user', Seq: 1, CreatedAt: '2026-12-04T10:00:01Z',
      Content: [{ type: 'text', text: '持续显示ingress nginx controller的日志' }],
    },
    {
      ID: 'm2', Role: 'assistant', Seq: 2, CreatedAt: '2026-12-04T10:00:09Z',
      Content: [
        { Type: 'text', Text: '明白，我再执行一次持续跟踪。这次我加上时间戳。' },
        { Type: 'tool_call', ToolCallID: 'call_1', ToolName: 'run_command' },
      ],
    },
    {
      ID: 'm3', Role: 'user', Seq: 3, CreatedAt: '2026-12-04T10:00:09Z',
      Content: [{ Type: 'tool_result', ToolCallID: 'call_1', Text: 'the user stopped this run' }],
    },
    {
      ID: 'm4', Role: 'assistant', Seq: 4, CreatedAt: '2026-12-04T10:00:10Z',
      Content: [{ Type: 'text', Text: '你在运行途中停止了这次跟踪。' }],
    },
  ];
  const stopped = {
    ...toolRun,
    ID: 'run1',
    ToolCallID: 'call_1',
    Command: 'kubectl -n ingress-nginx logs -f',
    Status: 'interrupted',
    ExitCode: null,
    CreatedAt: '2026-12-04T10:00:03Z',
    Output: '',
    OutputBytes: 0,
    OutputLines: 0,
  };
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': {
      conversation,
      messages,
      tool_runs: [stopped],
    },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.locator('div.cmd')).toHaveCount(1);
  await expect(page.getByText('你在运行途中停止了这次跟踪。')).toBeVisible();
  await expect(page.getByText('明白，我再执行一次持续跟踪。这次我加上时间戳。')).toHaveCount(0);
  const order = await page.locator('.console-thread > *').evaluateAll((elements) =>
    elements.map((element) => {
      if (element.classList.contains('cmd')) return 'cmd';
      const text = element.querySelector('p, .md-para')?.textContent ?? '';
      return `msg:${text}`;
    }),
  );
  expect(order).toEqual([
    'msg:持续显示ingress nginx controller的日志',
    'cmd',
    'msg:你在运行途中停止了这次跟踪。',
  ]);
});

test('a multi-step turn shows only the final command card', async ({ page }) => {
  const messages = [
    {
      ID: 'm1', Role: 'user', Seq: 1, CreatedAt: '2026-12-04T10:00:01Z',
      Content: [{ type: 'text', text: '持续显示ingress nginx controller的日志' }],
    },
    {
      ID: 'm2', Role: 'assistant', Seq: 2, CreatedAt: '2026-12-04T10:00:09Z',
      Content: [{ Type: 'tool_call', ToolCallID: 'call_1', ToolName: 'run_command' }],
    },
    {
      ID: 'm3', Role: 'user', Seq: 3, CreatedAt: '2026-12-04T10:00:09Z',
      Content: [{ Type: 'tool_result', ToolCallID: 'call_1', Text: 'pod list' }],
    },
    {
      ID: 'm4', Role: 'assistant', Seq: 4, CreatedAt: '2026-12-04T10:00:10Z',
      Content: [{ Type: 'tool_call', ToolCallID: 'call_2', ToolName: 'run_command' }],
    },
    {
      ID: 'm5', Role: 'user', Seq: 5, CreatedAt: '2026-12-04T10:00:10Z',
      Content: [{ Type: 'tool_result', ToolCallID: 'call_2', Text: 'logs' }],
    },
    {
      ID: 'm6', Role: 'assistant', Seq: 6, CreatedAt: '2026-12-04T10:00:11Z',
      Content: [{ Type: 'text', Text: 'Started.' }],
    },
  ];
  const discovery = {
    ...toolRun,
    ID: 'run1',
    ToolCallID: 'call_1',
    Command: 'kubectl get pods -A -l app.kubernetes.io/name=ingress-nginx',
    Purpose: '查找 ingress-nginx Pod',
    CreatedAt: '2026-12-04T10:00:02Z',
  };
  const logs = {
    ...toolRun,
    ID: 'run2',
    ToolCallID: 'call_2',
    Command: 'kubectl -n ingress-nginx logs -f',
    Purpose: '找到 3 个 Pod，下面启动日志跟随',
    CreatedAt: '2026-12-04T10:00:03Z',
  };
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': {
      conversation,
      messages,
      tool_runs: [discovery, logs],
    },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  // The stored turn is not running, so its steps are folded; only the final card and the
  // answer are visible.
  const trace = page.locator('.console-trace');
  await expect(trace).toHaveCount(1);
  await expect(trace.locator('.trace-toggle')).toContainText('2 steps');
  await expect(page.getByText('查找 ingress-nginx Pod')).toHaveCount(0);
  await expect(page.getByText('找到 3 个 Pod，下面启动日志跟随')).toHaveCount(0);
  const order = await page.locator('.console-thread > *').evaluateAll((elements) =>
    elements.map((element) => {
      if (element.classList.contains('cmd')) return 'cmd';
      if (element.classList.contains('console-trace')) return 'trace';
      const who = element.querySelector('.console-who')?.textContent ?? '';
      const text = element.querySelector('p, .md-para')?.textContent ?? '';
      return `${who}:${text}`;
    }),
  );
  expect(order).toEqual([
    'You:持续显示ingress nginx controller的日志',
    'trace',
    'cmd',
    'Assistant:Started.',
  ]);
  // The fold opens to the turn's steps and closes again.
  await trace.locator('.trace-toggle').click();
  await expect(page.getByText('查找 ingress-nginx Pod')).toBeVisible();
  await expect(page.getByText('找到 3 个 Pod，下面启动日志跟随')).toBeVisible();
  await trace.locator('.trace-toggle').click();
  await expect(page.getByText('查找 ingress-nginx Pod')).toHaveCount(0);
  await expect(page.locator('div.cmd')).toHaveCount(1);
  await expect(page.locator('.cmd-line')).toContainText('kubectl -n ingress-nginx logs -f');
  await expect(page.getByText('kubectl get pods -A', { exact: false })).toHaveCount(0);
});

test('an analysis-only turn shows its steps and no card', async ({ page }) => {
  // The model read the cluster to answer, but that output went to the model. The turn's
  // result is the text answer; its command stays a step sentence with no card.
  const messages = [
    {
      ID: 'm1', Role: 'user', Seq: 1, CreatedAt: '2026-12-04T10:00:00Z',
      Content: [{ type: 'text', text: 'ingress-nginx 里有多少个 Pod？' }],
    },
    {
      ID: 'm2', Role: 'assistant', Seq: 2, CreatedAt: '2026-12-04T10:00:02Z',
      Content: [{ Type: 'tool_call', ToolCallID: 'call_1', ToolName: 'run_command' }],
    },
    {
      ID: 'm3', Role: 'user', Seq: 3, CreatedAt: '2026-12-04T10:00:03Z',
      Content: [{ Type: 'tool_result', ToolCallID: 'call_1', Text: 'pod list' }],
    },
    {
      ID: 'm4', Role: 'assistant', Seq: 4, CreatedAt: '2026-12-04T10:00:04Z',
      Content: [{ Type: 'text', Text: '共有 3 个 Pod。' }],
    },
  ];
  const analysis = {
    ...toolRun,
    ID: 'run-analysis',
    ToolCallID: 'call_1',
    Mode: 'analysis',
    Purpose: '读取 ingress-nginx 的 Pod 列表',
    CreatedAt: '2026-12-04T10:00:01Z',
  };
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': { conversation, messages, tool_runs: [analysis] },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const trace = page.locator('.console-trace');
  await expect(trace).toHaveCount(1);
  await expect(trace.locator('.trace-toggle')).toContainText('1 step');
  await expect(page.getByText('读取 ingress-nginx 的 Pod 列表')).toHaveCount(0);
  await trace.locator('.trace-toggle').click();
  await expect(page.getByText('读取 ingress-nginx 的 Pod 列表')).toBeVisible();
  await expect(page.getByText('共有 3 个 Pod。')).toBeVisible();
  await expect(page.locator('div.cmd')).toHaveCount(0);
});

test('search opens a folded trace at the matching step', async ({ page }) => {
  // The step text exists only inside the folded trace; the hit must open it and mark it.
  const messages = [
    {
      ID: 'm1', Role: 'user', Seq: 1, CreatedAt: '2026-12-04T10:00:00Z',
      Content: [{ type: 'text', text: '看看 ingress-nginx 的 Pod' }],
    },
    {
      ID: 'm2', Role: 'assistant', Seq: 2, CreatedAt: '2026-12-04T10:00:02Z',
      Content: [{ Type: 'tool_call', ToolCallID: 'call_1', ToolName: 'run_command' }],
    },
    {
      ID: 'm3', Role: 'user', Seq: 3, CreatedAt: '2026-12-04T10:00:03Z',
      Content: [{ Type: 'tool_result', ToolCallID: 'call_1', Text: 'pod list' }],
    },
    {
      ID: 'm4', Role: 'assistant', Seq: 4, CreatedAt: '2026-12-04T10:00:04Z',
      Content: [{ Type: 'text', Text: '共有 3 个 Pod。' }],
    },
  ];
  const analysis = {
    ...toolRun,
    ID: 'run-search',
    ToolCallID: 'call_1',
    Mode: 'analysis',
    Purpose: '查找 ingress-nginx 的 Pod',
    CreatedAt: '2026-12-04T10:00:01Z',
  };
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': { conversation, messages, tool_runs: [analysis] },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.getByText('查找 ingress-nginx 的 Pod')).toHaveCount(0);

  await page.getByRole('button', { name: 'Search in conversation' }).click();
  await page.getByRole('textbox', { name: /search this conversation/i }).fill('查找 ingress');
  await expect(page.getByText('查找 ingress-nginx 的 Pod')).toBeVisible();
  await expect(page.locator('mark.search-current')).toHaveCount(1);
});

test('assistant answers are plain text and user inputs are balloons', async ({ page }) => {
  // The assistant's answer is conversation text, not a bubble, and it carries no icon.
  // The user's input keeps the balloon; the speaker labels stay for assistive tech.
  const messages = [
    { ID: 'm1', Role: 'user', Seq: 1, CreatedAt: '2026-12-04T10:00:01Z', Content: [{ type: 'text', text: 'first question' }] },
    { ID: 'm2', Role: 'assistant', Seq: 2, CreatedAt: '2026-12-04T10:00:02Z', Content: [{ type: 'text', text: 'first answer' }] },
    { ID: 'm3', Role: 'user', Seq: 3, CreatedAt: '2026-12-04T10:00:04Z', Content: [{ type: 'text', text: 'second question' }] },
    { ID: 'm4', Role: 'assistant', Seq: 4, CreatedAt: '2026-12-04T10:00:05Z', Content: [{ type: 'text', text: 'second answer' }] },
  ];
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': { conversation, messages, tool_runs: [] },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');

  await expect(page.locator('.console-sender')).toHaveCount(0);
  await expect(page.locator('.console-msg.user .console-bubble')).toHaveCount(2);
  await expect(page.locator('.console-answer')).toHaveCount(2);
  await expect(page.locator('.console-bubble', { hasText: 'first answer' })).toHaveCount(0);
  await expect(page.locator('.console-bubble', { hasText: 'second answer' })).toHaveCount(0);
  await expect(page.locator('.console-who').first()).toHaveClass(/sr-only/);
  await expect(page.locator('.console-who', { hasText: 'Assistant' })).toHaveCount(2);
});

test('renders a markdown table from the assistant as a real table', async ({ page }) => {
  // The reported bug: a pipe table arrived as literal text, so the header separator row
  // showed as "|---|" and the columns were unreadable.
  const reply = [
    '| # | Namespace | Note |',
    '|---|:---|---:|',
    '| 1 | default | main |',
    '| 2 | my | app |',
  ].join('\n');
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': {
      conversation,
      messages: [
        {
          ID: 'm1', Role: 'user', Seq: 1, CreatedAt: '2026-12-04T10:00:00Z',
          Content: [{ type: 'text', text: 'list namespaces' }],
        },
        {
          ID: 'm2', Role: 'assistant', Seq: 2, CreatedAt: '2026-12-04T10:00:01Z',
          Content: [{ type: 'text', Text: reply }],
        },
      ],
      tool_runs: [],
    },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const table = page.locator('.md-table');
  await expect(table).toBeVisible();
  await expect(table.locator('th')).toHaveText(['#', 'Namespace', 'Note']);
  await expect(table.locator('tbody tr')).toHaveCount(2);
  await expect(table.locator('tbody tr').first().locator('td')).toHaveText([
    '1', 'default', 'main',
  ]);
  // The separator row must not leak through as literal text.
  await expect(page.getByText('|---|')).toHaveCount(0);
});

test('renders nested lists and joins continuation lines', async ({ page }) => {
  const reply = [
    'Namespaces:',
    '- system',
    '  - kube-system',
    '  - kube-public',
    '- workloads',
    '  runs here',
  ].join('\n');
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': {
      conversation,
      messages: [
        {
          ID: 'm1', Role: 'assistant', Seq: 1, CreatedAt: '2026-12-04T10:00:00Z',
          Content: [{ type: 'text', Text: reply }],
        },
      ],
      tool_runs: [],
    },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  // One outer list with one nested list inside its first item.
  await expect(page.locator('.md-list > li > .md-list')).toHaveCount(1);
  await expect(page.locator('.md-list > li > .md-list > li')).toHaveCount(2);
  await expect(page.getByText('kube-system')).toBeVisible();
  // The indented line continues the item above it instead of becoming a paragraph.
  const outerItems = page.locator('.md-list').first().locator(':scope > li');
  await expect(outerItems).toHaveCount(2);
  await expect(outerItems.nth(1)).toContainText('workloads runs here');
});

test('an ordered list keeps the number it starts at', async ({ page }) => {
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': {
      conversation,
      messages: [
        {
          ID: 'm1', Role: 'assistant', Seq: 1, CreatedAt: '2026-12-04T10:00:00Z',
          Content: [{ type: 'text', Text: '14. logging\n15. monitoring' }],
        },
      ],
      tool_runs: [],
    },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const list = page.locator('ol.md-list');
  await expect(list).toHaveAttribute('start', '14');
  await expect(list.locator(':scope > li')).toHaveCount(2);
  await expect(list.locator(':scope > li').first()).toHaveText('logging');
});

test('shows a typed command as initiated by you', async ({ page }) => {
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': {
      ...detail,
      tool_runs: [{ ...toolRun, Initiator: 'user' }],
    },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.getByText('you', { exact: true })).toBeVisible();
});

/** The visible and full heights of the first command card's output box. */
function outputMetrics(page: Page) {
  return page.locator('.cmd-out').first().evaluate((el) => ({
    clientHeight: el.clientHeight,
    scrollHeight: el.scrollHeight,
    scrollTop: el.scrollTop,
  }));
}

/** The distance from the output box's visible bottom to the end of its content. */
async function outputDistance(page: Page) {
  const metrics = await outputMetrics(page);
  return metrics.scrollHeight - metrics.clientHeight - metrics.scrollTop;
}

const manyLines = Array.from(
  { length: 300 },
  (_, index) => `${String(index).padStart(3, '0')}  2026-12-04T10:00:00Z  a fairly long log line for the pod`,
).join('\n');

test('an interrupted follow opens at its last lines', async ({ page }) => {
  // A stopped `logs -f` was being watched at the bottom; reloading the conversation must
  // show the tail the user was reading, not the first line from hours ago.
  const stopped = {
    ...toolRun,
    ID: 'run9',
    Command: 'kubectl -n my logs -f jenkins-0',
    Status: 'interrupted',
    ExitCode: null,
    Output: manyLines,
    OutputBytes: manyLines.length,
    OutputLines: 300,
  };
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': { ...detail, tool_runs: [stopped] },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect.poll(() => outputMetrics(page).then((m) => m.scrollTop)).toBeGreaterThan(0);
  expect(await outputDistance(page)).toBeLessThanOrEqual(24);
});

test('a finished long output still opens at its top', async ({ page }) => {
  const finished = {
    ...toolRun,
    Output: manyLines,
    OutputBytes: manyLines.length,
    OutputLines: 300,
  };
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': { ...detail, tool_runs: [finished] },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.getByRole('button', { name: 'Expand' })).toBeVisible();
  expect((await outputMetrics(page)).scrollTop).toBe(0);
});

test("live output stays pinned to its card's bottom", async ({ page }) => {
  const chunk = JSON.stringify({ type: 'output_chunk', stream: 'stdout', data: `${manyLines}\n` });
  const started = JSON.stringify({
    type: 'command_started',
    tool_run_id: 'r1',
    command: 'kubectl -n my logs -f jenkins-0',
    classification: 'read_only',
    initiator: 'user',
  });
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': { ...detail, tool_runs: [] },
  });
  await page.route('**/k8s-access/api/v1/me/assistant/console/messages', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'text/event-stream',
      // No terminal event: the card must show what was streamed.
      body: `data: ${started}\n\ndata: ${chunk}\n\n`,
    }),
  );
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('textbox', { name: /command or question/i }).fill('kubectl -n my logs -f jenkins-0');
  await page.getByRole('button', { name: 'Run' }).click();
  await expect(page.getByText('running').first()).toBeVisible();
  // Wait for the streamed text, not just the empty live card: an empty box is trivially
  // at its bottom.
  await expect(page.locator('.cmd-out pre')).toContainText('a fairly long log line');
  await expect.poll(() => outputDistance(page)).toBeLessThanOrEqual(24);
});

test('the running badge shines while a command streams', async ({ page }) => {
  const started = JSON.stringify({
    type: 'command_started',
    tool_run_id: 'r1',
    command: 'kubectl -n my logs -f jenkins-0',
    classification: 'read_only',
    initiator: 'user',
  });
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': { ...detail, tool_runs: [] },
  });
  await page.route('**/k8s-access/api/v1/me/assistant/console/messages', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'text/event-stream',
      // No terminal event: the live card must stay in its running state.
      body: `data: ${started}\n\n`,
    }),
  );
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('textbox', { name: /command or question/i }).fill('kubectl -n my logs -f jenkins-0');
  await page.getByRole('button', { name: 'Run' }).click();
  const badge = page.locator('.badge.run');
  await expect(badge).toBeVisible();
  const animation = await badge.evaluate((el) => getComputedStyle(el).animationName);
  expect(animation).toBe('running-glow');
});

test('a stored running row and its live card render as one card', async ({ page }) => {
  // The transcript reload can fetch the row while its stream is still open. Drawing the
  // stored row too would show the same command twice, once stuck at "No output yet".
  const running = {
    ...toolRun,
    ID: 'r1',
    Command: 'kubectl -n my logs -f jenkins-0',
    Status: 'running',
    ExitCode: null,
    Output: '',
    OutputBytes: 0,
    OutputLines: 0,
  };
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': { ...detail, tool_runs: [running] },
  });
  const started = JSON.stringify({
    type: 'command_started',
    tool_run_id: 'r1',
    command: 'kubectl -n my logs -f jenkins-0',
    classification: 'read_only',
    initiator: 'user',
  });
  const chunk = JSON.stringify({
    type: 'output_chunk',
    stream: 'stdout',
    data: 'a line that only the live stream has\n',
  });
  await page.route('**/k8s-access/api/v1/me/assistant/console/messages', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'text/event-stream',
      body: `data: ${started}\n\ndata: ${chunk}\n\n`,
    }),
  );
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('textbox', { name: /command or question/i }).fill('kubectl -n my logs -f jenkins-0');
  await page.getByRole('button', { name: 'Run' }).click();

  await expect(page.locator('.cmd-out pre')).toContainText('only the live stream has');
  await expect(page.locator('div.cmd')).toHaveCount(1);
});

test('an intermediate model command shows its sentence and no card', async ({ page }) => {
  // The model marks a step with read_output=true. Drawing its card while it runs and
  // hiding it when the next step starts is the flash the user sees. The sentence is the
  // only visible trace of the step.
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': { ...detail, messages: [], tool_runs: [] },
  });
  const started = JSON.stringify({
    type: 'command_started',
    tool_run_id: 'r-step',
    command: 'kubectl get pods -A -l app.kubernetes.io/name=ingress-nginx',
    classification: 'read_only',
    initiator: 'assistant',
    read_output: true,
    purpose: 'Find the ingress-nginx controller pods',
  });
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1/messages', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'text/event-stream',
      // No terminal event: the live step must stay on screen.
      body: `data: ${started}\n\n`,
    }),
  );
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('textbox', { name: /command or question/i }).fill('show the ingress-nginx logs');
  await page.getByRole('button', { name: 'Send' }).click();

  await expect(page.getByText('Find the ingress-nginx controller pods')).toBeVisible();
  await expect(page.locator('div.cmd')).toHaveCount(0);
});

test('a finished intermediate step never draws its card while the turn waits', async ({ page }) => {
  // command_finished triggers a transcript reload. Until the next step starts, the stored
  // intermediate row is the turn's latest command, so the position rule alone would draw
  // its card for a moment. The reloaded row must stay cardless.
  await signedIn(page);
  const storedStep = {
    ...toolRun,
    ID: 'r-step',
    Mode: 'analysis',
    Command: 'kubectl get pods -A -l app.kubernetes.io/name=ingress-nginx',
    Purpose: 'Find the ingress-nginx controller pods',
  };
  let detailCalls = 0;
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1', (route) => {
    detailCalls += 1;
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        conversation,
        messages: [],
        tool_runs: detailCalls > 1 ? [storedStep] : [],
      }),
    });
  });
  const started = JSON.stringify({
    type: 'command_started',
    tool_run_id: 'r-step',
    command: 'kubectl get pods -A -l app.kubernetes.io/name=ingress-nginx',
    classification: 'read_only',
    initiator: 'assistant',
    read_output: true,
    purpose: 'Find the ingress-nginx controller pods',
  });
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1/messages', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'text/event-stream',
      // No run_finished: the turn is still going, as it is between two steps.
      body: `data: ${started}\n\ndata: {"type":"command_finished","exit_code":0}\n\n`,
    }),
  );
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('textbox', { name: /command or question/i }).fill('show the ingress-nginx logs');
  await page.getByRole('button', { name: 'Send' }).click();

  await expect.poll(() => detailCalls).toBeGreaterThan(1);
  await expect(page.getByText('Find the ingress-nginx controller pods')).toBeVisible();
  await expect(page.locator('div.cmd')).toHaveCount(0);
});

test('a finished display step never draws its card while the turn waits', async ({ page }) => {
  // The model can mark a command display and still run another one. Between this step's
  // end and the next step's start the stored row is the turn's latest command, so the
  // position rule alone would draw its card for a moment. The live hide decision must
  // carry over to the reloaded row.
  await signedIn(page);
  const storedStep = {
    ...toolRun,
    ID: 'r-display',
    Command: 'kubectl get pods -o wide',
    Mode: 'display',
    Purpose: 'Inspect the pods',
    CreatedAt: '2026-12-04T10:00:01Z',
  };
  let detailCalls = 0;
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1', (route) => {
    detailCalls += 1;
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        conversation,
        messages: [],
        tool_runs: detailCalls > 1 ? [storedStep] : [],
      }),
    });
  });
  const started = JSON.stringify({
    type: 'command_started',
    tool_run_id: 'r-display',
    command: 'kubectl get pods -o wide',
    classification: 'read_only',
    initiator: 'assistant',
    read_output: false,
    purpose: 'Inspect the pods',
  });
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1/messages', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'text/event-stream',
      // No run_finished: the turn is still going, as it is between two steps.
      body: `data: ${started}\n\ndata: {"type":"command_finished","exit_code":0}\n\n`,
    }),
  );
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('textbox', { name: /command or question/i }).fill('show the ingress-nginx logs');
  await page.getByRole('button', { name: 'Send' }).click();

  await expect.poll(() => detailCalls).toBeGreaterThan(1);
  await expect(page.getByText('Inspect the pods')).toBeVisible();
  await expect(page.locator('div.cmd')).toHaveCount(0);
});

test('the final model command keeps its live card', async ({ page }) => {
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': { ...detail, messages: [], tool_runs: [] },
  });
  const started = JSON.stringify({
    type: 'command_started',
    tool_run_id: 'r-final',
    command: 'kubectl -n ingress-nginx logs -f',
    classification: 'read_only',
    initiator: 'assistant',
    read_output: false,
    follow: true,
    purpose: 'Follow all three controller logs',
  });
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1/messages', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'text/event-stream',
      body: `data: ${started}\n\n`,
    }),
  );
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('textbox', { name: /command or question/i }).fill('show the ingress-nginx logs');
  await page.getByRole('button', { name: 'Send' }).click();

  await expect(page.getByText('Follow all three controller logs')).toBeVisible();
  await expect(page.locator('div.cmd')).toHaveCount(1);
  await expect(page.locator('.cmd-line')).toContainText('kubectl -n ingress-nginx logs -f');
});

test('an assistant display command that is not a follow draws no live card', async ({ page }) => {
  // The model can mark a command display and still run another command after it. Its
  // card is drawn only once the stored row proves it ended the turn.
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': { ...detail, messages: [], tool_runs: [] },
  });
  const started = JSON.stringify({
    type: 'command_started',
    tool_run_id: 'r-maybe',
    command: 'kubectl get pods -o wide',
    classification: 'read_only',
    initiator: 'assistant',
    read_output: false,
    purpose: 'Inspect the pods before following logs',
  });
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1/messages', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'text/event-stream',
      body: `data: ${started}\n\n`,
    }),
  );
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('textbox', { name: /command or question/i }).fill('show the ingress-nginx logs');
  await page.getByRole('button', { name: 'Send' }).click();

  await expect(page.getByText('Inspect the pods before following logs')).toBeVisible();
  await expect(page.locator('div.cmd')).toHaveCount(0);
});

test('an idle-stopped follow says why instead of exit -1', async ({ page }) => {
  // The executor stops a follow after five minutes without output. That is a stop, not
  // a crash: the card must say so and must not offer a failure-looking exit -1.
  const idleRun = {
    ...toolRun,
    ID: 'run-idle',
    Command: 'kubectl -n my logs -f deploy/web',
    Status: 'finished',
    FinishReason: 'idle',
    ExitCode: -1,
    Output: 'first line\nsecond line',
    OutputBytes: 23,
    OutputLines: 2,
  };
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': { ...detail, tool_runs: [idleRun] },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const card = page.locator('div.cmd', { hasText: 'kubectl -n my logs -f deploy/web' });
  await expect(card.locator('.badge.stopped')).toHaveText('stopped');
  await expect(card.getByText(/stopped after 5 minutes without output/i)).toBeVisible();
  await expect(card.getByText('exit -1')).toHaveCount(0);
});

test('a medium output fits without a scrollbar', async ({ page }) => {
  // 15 lines overflow the old 96px cap. They should still fit: a scrollbar is for very
  // long output, not for an ordinary pod list.
  const output = Array.from({ length: 15 }, (_, index) => `pod-${index}   1/1   Running`).join('\n');
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': {
      ...detail,
      tool_runs: [{ ...toolRun, Output: output, OutputLines: 15 }],
    },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const metrics = await outputMetrics(page);
  expect(metrics.scrollHeight).toBeLessThanOrEqual(metrics.clientHeight + 1);
  // Nothing is hidden, so there is nothing to expand.
  await expect(page.getByRole('button', { name: 'Expand' })).toHaveCount(0);
});

test('a line cut off sideways shows Expand, which widens the card', async ({ page }) => {
  await page.setViewportSize({ width: 1680, height: 900 });
  const long = 'x'.repeat(400);
  const wideRun = {
    ...toolRun,
    ID: 'run-wide',
    Command: 'kubectl get pods -A -o wide',
    Output: `NAME READY\n${long}`,
    OutputBytes: 411,
    OutputLines: 2,
  };
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': { ...detail, tool_runs: [wideRun] },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const card = page.locator('div.cmd');
  const thread = await page.locator('.console-thread').boundingBox();
  const before = await card.boundingBox();
  expect(before!.width).toBeCloseTo(thread!.width, 0);
  // Only the width is hidden, yet the action is offered.
  await expect(page.getByRole('button', { name: 'Expand' })).toBeVisible();
  await page.getByRole('button', { name: 'Expand' }).click();
  await expect(page.getByRole('button', { name: 'Collapse', exact: true })).toBeVisible();
  const after = await card.boundingBox();
  const scroller = await page.locator('.console-thread-scroll').evaluate((el) => ({
    clientWidth: el.clientWidth,
    left: el.getBoundingClientRect().left,
  }));
  // It widens past the 960 column to the transcript's full width.
  expect(after!.width).toBeCloseTo(scroller.clientWidth, 0);
  expect(after!.width).toBeGreaterThan(before!.width + 100);
  expect(after!.x).toBeCloseTo(scroller.left, 0);
  // The wider card stays inside the transcript; it does not scroll the conversation.
  const overflow = await page
    .locator('.console-thread-scroll')
    .evaluate((el) => el.scrollWidth > el.clientWidth + 1);
  expect(overflow).toBe(false);
  // Pre formatting is kept: long lines still do not wrap.
  await expect(page.locator('.cmd-out pre')).toHaveCSS('white-space', 'pre');
  await page.getByRole('button', { name: 'Collapse', exact: true }).click();
  const collapsed = await card.boundingBox();
  expect(collapsed!.width).toBeCloseTo(before!.width, 0);
});

test('a very long output clamps, and Expand reveals more of it', async ({ page }) => {
  const output = Array.from(
    { length: 300 },
    (_, index) => `${String(index).padStart(3, '0')}  2026-12-04T10:00:00Z  a fairly long log line for the pod`,
  ).join('\n');
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': {
      ...detail,
      tool_runs: [{ ...toolRun, Output: output, OutputLines: 300 }],
    },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');

  // The link appears only because this output is clamped.
  await expect(page.getByRole('button', { name: 'Expand' })).toBeVisible();
  const before = await outputMetrics(page);
  // Long output still has its own scrollbar, inside a generous cap (~half the window).
  expect(before.scrollHeight).toBeGreaterThan(before.clientHeight);
  expect(before.clientHeight).toBeGreaterThan(200);

  await page.getByRole('button', { name: 'Expand' }).click();
  await expect.poll(() => outputMetrics(page).then((m) => m.clientHeight)).toBeGreaterThan(
    before.clientHeight,
  );
});

test('survives a truncated stream without hanging on working', async ({ page }) => {
  await signedIn(page);
  await page.route('**/k8s-access/api/v1/me/assistant/console/messages', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'text/event-stream',
      body: 'data: {"type":"command_started","tool_run_id":"r1","command":"kubectl get pods"}\n\n',
    }),
  );
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('textbox', { name: /command or question/i }).fill('kubectl get pods');
  await page.getByRole('button', { name: 'Run' }).click();
  // The stream ended with no command_finished. The UI must leave the running state and
  // say so rather than spinning forever.
  await expect(page.getByText(/connection lost/i).first()).toBeVisible();
  await expect(page.getByRole('button', { name: 'Run' })).toBeEnabled();
  // The box emptied on send; a connection that died mid-run gives the text back.
  await expect(page.getByRole('textbox', { name: /command or question/i }))
    .toHaveValue('kubectl get pods');
});

test('the conversation list hover shows the full name and creation time', async ({ page }) => {
  const longTitle = 'Investigate checkout timeouts during the Black Friday peak';
  const longConversation = {
    ...conversation,
    id: 'conv-long',
    title: longTitle,
  };
  const listRequest = page.waitForRequest(
    (request) =>
      request.method() === 'GET' &&
      request.url().includes('/api/v1/me/assistant/conversations'),
  );
  await signedIn(page, {
    '/api/v1/me/assistant/conversations': {
      conversations: [conversation, longConversation],
    },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await listRequest;

  const row = page.locator('.console-convo-row[data-conversation-id="conv-long"]');
  await expect(row.locator('.console-convo-title')).toHaveText(longTitle);
  await row.hover();

  const hover = page.locator('.convo-hover-pop');
  await expect(hover).toBeVisible();
  await expect(hover.locator('.convo-hover-title')).toHaveText(longTitle);
  await expect(hover.locator('.convo-hover-time')).toHaveText('Dec 4, 2026, 10:00 AM');
  await expect(hover).not.toContainText('Created');
});

test('a user bubble shows its time and copy action on hover', async ({ page }) => {
  await page.context().grantPermissions(['clipboard-read', 'clipboard-write']);
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');

  const message = page.locator('.console-msg.user').first();
  const meta = message.locator('.console-bubble-meta');
  await expect(meta).toHaveCSS('opacity', '0');

  await message.locator('.console-bubble').hover();
  await expect(meta).toHaveCSS('opacity', '1');
  await expect(meta.locator('.console-bubble-time')).toHaveText('Dec 4, 2026, 10:00 AM');

  const copy = meta.getByRole('button', { name: 'Copy message' });
  await copy.hover();
  await expect(page.getByRole('tooltip')).toContainText('Copy');

  await copy.click();
  await expect
    .poll(() => page.evaluate(() => navigator.clipboard.readText()))
    .toBe('show pods');
  await expect(page.getByRole('tooltip')).toContainText('Copied');
});
