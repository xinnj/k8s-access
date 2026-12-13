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
const accessClusters = {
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
};
const conversation = {
  id: 'conv1',
  cluster_id: 'c1',
  cluster_name: 'prod',
  title: 'existing chat',
  status: 'active',
  last_activity_at: '2026-12-04T10:00:00Z',
};

const messages = [
  {
    ID: 'm1', Role: 'user', Seq: 1, CreatedAt: '2026-12-04T10:00:01Z',
    Content: [{ type: 'text', text: '持续显示 ingress-nginx controller 的日志' }],
  },
  {
    ID: 'm2', Role: 'assistant', Seq: 2, CreatedAt: '2026-12-04T10:00:09Z',
    Content: [{ Type: 'tool_call', ToolCallID: 'call_1', ToolName: 'run_command' }],
  },
  {
    ID: 'm3', Role: 'user', Seq: 3, CreatedAt: '2026-12-04T10:00:09Z',
    Content: [{ Type: 'tool_result', ToolCallID: 'call_1', Text: 'logs' }],
  },
  {
    ID: 'm4', Role: 'assistant', Seq: 4, CreatedAt: '2026-12-04T10:00:10Z',
    Content: [{ Type: 'text', Text: '已开始持续输出 3 个 controller Pod 的日志。' }],
  },
];

const runs = [
  {
    ID: 'run1',
    Command: 'kubectl logs -f -n ingress-nginx -l app.kubernetes.io/name=ingress-nginx',
    Classification: 'read_only',
    Mode: 'display',
    Initiator: 'assistant',
    Status: 'finished',
    ExitCode: 0,
    Output: 'line one\nline two',
    OutputBytes: 18,
    OutputLines: 2,
    Sensitive: false,
    ToolCallID: 'call_1',
    Purpose: 'Follow the controller logs',
    CreatedAt: '2026-12-04T10:00:03Z',
  },
];

const detail = { conversation, messages, tool_runs: runs };

type Fixtures = Record<string, unknown>;

async function signedIn(page: Page, fixtures: Fixtures = {}) {
  await page.route('**/k8s-access/api/v1/me', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(me) }),
  );
  await page.route('**/k8s-access/api/v1/me/access', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(accessClusters),
    }),
  );
  const all: Fixtures = {
    '/api/v1/me/assistant/status': {
      enabled: true, configured: true, console_available: true, ai_enabled: true,
    },
    '/api/v1/me/assistant/clusters': clusters,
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

/** One layout snapshot: separate boundingBox calls can straddle a relayout. */
async function layout(page: Page) {
  return page.evaluate(() => {
    const rect = (selector: string) =>
      document.querySelector(selector)?.getBoundingClientRect().toJSON() ?? null;
    return {
      scroll: rect('.console-thread-scroll'),
      thread: rect('.console-thread'),
      userRow: rect('.console-msg.user'),
      bubble: rect('.console-msg.user .console-bubble'),
      answerRow: rect('.console-msg.assistant'),
      answer: rect('.console-answer'),
      card: rect('div.cmd'),
      composer: rect('.console-composer'),
    };
  });
}

test('every conversation element shares the 960 column', async ({ page }) => {
  await page.setViewportSize({ width: 1680, height: 900 });
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.locator('div.cmd')).toHaveCount(1);
  const boxes = await layout(page);
  expect(boxes.thread && boxes.scroll && boxes.card && boxes.composer).toBeTruthy();
  // 960 px column, centered in the scroll area.
  expect(boxes.thread!.width).toBeCloseTo(960, 0);
  expect(
    Math.abs(boxes.thread!.left - boxes.scroll!.left - (boxes.scroll!.right - boxes.thread!.right)),
  ).toBeLessThanOrEqual(1);
  // The user row, answer row, card and composer all share that column.
  expect(boxes.userRow!.width).toBeCloseTo(960, 0);
  expect(boxes.answerRow!.width).toBeCloseTo(960, 0);
  expect(boxes.composer!.width).toBeCloseTo(960, 0);
  expect(boxes.userRow!.left).toBeCloseTo(boxes.thread!.left, 0);
  // The balloon stays right-aligned on the column's right edge; the answer starts on its
  // left edge.
  expect(Math.abs(boxes.bubble!.right - boxes.userRow!.right)).toBeLessThanOrEqual(2);
  expect(Math.abs(boxes.answer!.left - boxes.answerRow!.left)).toBeLessThanOrEqual(2);
  // The card uses the whole thread column.
  expect(boxes.card!.width).toBeCloseTo(boxes.thread!.width, 0);
  // The composer shares the column's center.
  expect(
    Math.abs(
      boxes.composer!.left + boxes.composer!.width / 2 -
        (boxes.thread!.left + boxes.thread!.width / 2),
    ),
  ).toBeLessThanOrEqual(1);
});

test('the composer follows the transcript scrollbar', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.locator('div.cmd')).toHaveCount(1);
  const boxes = await page.evaluate(() => {
    const scroller = document.querySelector('.console-thread-scroll') as HTMLElement;
    const main = document.querySelector('.console-main') as HTMLElement;
    // Simulate a classic scrollbar: its width comes off the thread's content box and
    // the footer column is told to reserve the same width.
    const real = scroller.offsetWidth - scroller.clientWidth;
    scroller.style.paddingRight = '15px';
    main.style.setProperty('--console-scrollbar', `${real + 15}px`);
    const rect = (selector: string) =>
      document.querySelector(selector)!.getBoundingClientRect().toJSON();
    return {
      thread: rect('.console-thread'),
      card: rect('div.cmd'),
      composer: rect('.console-composer'),
    };
  });
  expect(boxes.thread.left).toBeCloseTo(boxes.composer.left, 0);
  expect(boxes.thread.right).toBeCloseTo(boxes.composer.right, 0);
  expect(boxes.card.right).toBeCloseTo(boxes.composer.right, 0);
});

test('the list panel never scrolls horizontally', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.locator('.console-list')).toBeVisible();
  const metrics = await page.evaluate(() => {
    const list = document.querySelector('.console-list')!;
    return { clientWidth: list.clientWidth, scrollWidth: list.scrollWidth };
  });
  expect(metrics.scrollWidth).toBeLessThanOrEqual(metrics.clientWidth);
});

test('New conversation lives in the list panel', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const list = page.locator('.console-list');
  const button = list.getByRole('button', { name: /new conversation/i });
  await expect(button).toBeVisible();
  const widths = await page.evaluate(() => {
    const rect = (selector: string) =>
      document.querySelector(selector)?.getBoundingClientRect().toJSON() ?? null;
    return { list: rect('.console-list'), button: rect('.console-list .console-new') };
  });
  expect(widths.button && widths.list).toBeTruthy();
  expect(widths.button!.width).toBeGreaterThan(widths.list!.width - 40);
  await expect(
    page.locator('.console-main').getByRole('button', { name: /new conversation/i }),
  ).toHaveCount(0);
});

test('a narrow panel uses its width without overflow', async ({ page }) => {
  await page.setViewportSize({ width: 1024, height: 800 });
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.locator('div.cmd')).toHaveCount(1);
  const boxes = await layout(page);
  expect(boxes.thread!.width).toBeLessThanOrEqual(boxes.scroll!.width + 1);
  expect(boxes.card!.right).toBeLessThanOrEqual(boxes.scroll!.right + 1);
  expect(boxes.thread!.width).toBeCloseTo(boxes.scroll!.width, 0);
});
