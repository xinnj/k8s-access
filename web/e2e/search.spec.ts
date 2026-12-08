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

const detail = {
  conversation,
  messages: [
    {
      ID: 'm1',
      Role: 'assistant',
      Seq: 1,
      CreatedAt: '2026-12-04T10:00:00Z',
      Content: [{ type: 'text', Text: 'The container was killed: OOMKilled.' }],
    },
    {
      ID: 'm2',
      Role: 'assistant',
      Seq: 2,
      CreatedAt: '2026-12-04T10:00:01Z',
      Content: [{ type: 'text', Text: 'Raising the memory limit would help.' }],
    },
  ],
  tool_runs: [
    {
      ID: 'run1',
      Command: 'kubectl describe pod api-7f9',
      Classification: 'read_only',
      Mode: 'display',
      Initiator: 'assistant',
      Status: 'finished',
      ExitCode: 0,
      Output: 'Last State: Terminated\n  Reason: OOMKilled',
      OutputBytes: 40,
      OutputLines: 2,
      Sensitive: false,
    },
  ],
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
      body: JSON.stringify({ clusters: [], orphaned_clusters: [] }),
    }),
  );
  const all: Fixtures = {
    '/api/v1/me/assistant/status': { enabled: true, configured: true, console_available: true, ai_enabled: true },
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

test('opens search from the title-bar button', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('button', { name: /search this conversation/i }).click();
  await expect(page.getByRole('search')).toBeVisible();
  await expect(page.getByRole('textbox', { name: /search this conversation/i })).toBeFocused();
});

test('opens the same search bar with Ctrl+F', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  // Wait for the page to mount before sending the key, or the listener is not attached.
  await expect(page.getByRole('button', { name: /search this conversation/i })).toBeVisible();
  await page.keyboard.press('Control+f');
  await expect(page.getByRole('search')).toBeVisible();
});

test('closes the search bar on Escape from anywhere', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('button', { name: /search this conversation/i }).click();
  await expect(page.getByRole('search')).toBeVisible();
  // Focus leaves the search input when the user clicks a match or the transcript; Escape
  // must still dismiss the bar.
  await page.getByRole('textbox', { name: /command or question/i }).focus();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('search')).toHaveCount(0);
});

test('counts matches in prose and inside command output', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('button', { name: /search this conversation/i }).click();
  await page.getByRole('textbox', { name: /search this conversation/i }).fill('oomkilled');
  // Two places: the assistant's sentence and the command output.
  await expect(page.getByText('1 / 2')).toBeVisible();
  await page.getByRole('button', { name: /next match/i }).click();
  await expect(page.getByText('2 / 2')).toBeVisible();
});

test('counts hits inside a markdown table in reading order', async ({ page }) => {
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': {
      conversation,
      messages: [
        {
          ID: 'm1',
          Role: 'assistant',
          Seq: 1,
          CreatedAt: '2026-12-04T10:00:00Z',
          Content: [
            { type: 'text', Text: '| ns | note |\n|---|---|\n| default | default namespace |' },
          ],
        },
      ],
      tool_runs: [],
    },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.locator('.md-table')).toBeVisible();
  await page.getByRole('button', { name: /search this conversation/i }).click();
  await page.getByRole('textbox', { name: /search this conversation/i }).fill('default');
  await expect(page.getByText('1 / 2')).toBeVisible();
  await expect(page.locator('mark.search-hit')).toHaveCount(2);
  await page.getByRole('button', { name: /next match/i }).click();
  await expect(page.getByText('2 / 2')).toBeVisible();
});

test('counts every occurrence, not every matching card', async ({ page }) => {
  // The reported bug: the total counted matching cards, so one long output with five
  // hits reported "1 / 1" instead of five results.
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': {
      conversation,
      messages: [
        {
          ID: 'm1',
          Role: 'assistant',
          Seq: 1,
          CreatedAt: '2026-12-04T10:00:00Z',
          Content: [{ type: 'text', Text: 'OOMKilled twice: OOMKilled, OOMKilled.' }],
        },
      ],
      tool_runs: [
        {
          ...detail.tool_runs[0],
          Output: 'Reason: OOMKilled\nOOMKilled\nOOMKilled',
          OutputBytes: 50,
          OutputLines: 3,
        },
      ],
    },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('button', { name: /search this conversation/i }).click();
  await page.getByRole('textbox', { name: /search this conversation/i }).fill('oomkilled');

  await expect(page.getByText('1 / 6')).toBeVisible();
  await expect(page.locator('mark.search-hit')).toHaveCount(6);
  await expect(page.locator('mark.search-current')).toHaveCount(1);

  await page.getByRole('button', { name: /next match/i }).click();
  await expect(page.getByText('2 / 6')).toBeVisible();
  await page.getByRole('button', { name: /next match/i }).click();
  await expect(page.getByText('3 / 6')).toBeVisible();
  await page.getByRole('button', { name: /previous match/i }).click();
  await expect(page.getByText('2 / 6')).toBeVisible();
});

/** Whether the active match is inside the transcript's visible window. */
async function currentMarkVisible(page: Page) {
  const mark = await page.locator('mark.search-current').boundingBox();
  const scroller = await page.locator('.console-thread-scroll').boundingBox();
  if (!mark || !scroller) return false;
  return mark.y >= scroller.y && mark.y + mark.height <= scroller.y + scroller.height;
}

test('next and previous scroll to the active occurrence', async ({ page }) => {
  const messages = Array.from({ length: 30 }, (_, index) => ({
    ID: `m${index}`,
    Role: 'assistant',
    Seq: index + 1,
    CreatedAt: new Date(Date.UTC(2026, 11, 4, 10, 0, index)).toISOString(),
    Content: [
      {
        type: 'text',
        Text:
          index === 0 || index === 29
            ? `needle is here in message ${index}.`
            : `filler ${index}: ${'a line of filler text that takes space. '.repeat(4)}`,
      },
    ],
  }));
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': { conversation, messages, tool_runs: [] },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.locator('.console-msg')).toHaveCount(30);

  await page.getByRole('button', { name: /search this conversation/i }).click();
  await page.getByRole('textbox', { name: /search this conversation/i }).fill('needle');
  await expect(page.getByText('1 / 2')).toBeVisible();
  await expect(page.locator('mark.search-current')).toHaveCount(1);
  await expect.poll(() => currentMarkVisible(page)).toBe(true);

  await page.getByRole('button', { name: /next match/i }).click();
  await expect(page.getByText('2 / 2')).toBeVisible();
  await expect.poll(() => currentMarkVisible(page)).toBe(true);

  await page.getByRole('button', { name: /previous match/i }).click();
  await expect(page.getByText('1 / 2')).toBeVisible();
  await expect.poll(() => currentMarkVisible(page)).toBe(true);
});

test('expands a collapsed card that holds a match', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  // The card starts collapsed: its output is present but short.
  await page.getByRole('button', { name: /search this conversation/i }).click();
  await page.getByRole('textbox', { name: /search this conversation/i }).fill('terminated');
  await expect(page.getByText('1 / 1')).toBeVisible();
  await expect(page.getByText(/Reason: OOMKilled/)).toBeVisible();
});

test('shows no matches for an absent term', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('button', { name: /search this conversation/i }).click();
  await page.getByRole('textbox', { name: /search this conversation/i }).fill('nonexistent');
  await expect(page.getByText('0 / 0')).toBeVisible();
});
